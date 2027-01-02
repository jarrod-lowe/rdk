package lambda

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// runtimeFS holds lambdaruntime's source. That directory is a real package in
// rdk's module, so it is compiled, vetted and unit tested here; this embed is
// what ships it into the user's repo, byte for byte.
//
//go:embed lambdaruntime/*.go
var runtimeFS embed.FS

// buildFS holds the build program's source, shipped the same way: it is a real
// package main in rdk's module, tested there, emitted as rdk-managed/build/. Only its
// versions.go is another in projects, from a template (GoRequires).
//
//go:embed buildtool/*.go
var buildFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.tmpl"))

const (
	runtimeDir = "lambdaruntime"
	buildDir   = "buildtool"
	// buildOut is where the build program lands under rdk-managed/, so that
	// `go run ./rdk-managed/build` works.
	buildOut = "build"
	// versionsFile is the file of the build program that a template makes.
	versionsFile = "versions.go"
	// classificationFile is the file of the runtime that is only for projects with data classifications.
	classificationFile = "classification.go"
	// handlerAlias is how main.go refers to the user's handler package.
	handlerAlias = "userhandler"
	// callerAlias is how it refers to the package of the kind that calls the function.
	callerAlias = "caller"
)

// typeData names one input or output type as generated code spells it.
type typeData struct {
	Local     string // inside the handler package: ResizeRequest, events.S3Event
	Qualified string // outside it, in main.go: thumbnailer.ResizeRequest
	// Schema says that it is a schema's type, which need not be a struct.
	Schema bool
}

// codeData is what the three templates are given.
type codeData struct {
	ModulePath string
	Name       string
	// Package is the Go package name: Name with dashes removed. Validate
	// guarantees the result is a valid package name and not a keyword.
	Package string
	In, Out typeData
	// Classification is that of the function's data, or empty in a project with none.
	Classification string
	// Imports are the import specs after the standard-library group, sorted.
	Imports []string
}

// goRequires are the modules that the generated code imports, directly or not.
//
// golang.org/x/net is here although only the others import it: they ask for a
// version with a known vulnerability (GO-2026-7051). `go mod tidy` keeps the
// higher one, as an indirect requirement. Take it out when they ask for no less.
var goRequires = []string{
	"github.com/aws/aws-lambda-go",
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda",
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda/xrayconfig",
	"go.opentelemetry.io/contrib/propagators/aws",
	"go.opentelemetry.io/otel",
	"go.opentelemetry.io/otel/trace",
	"golang.org/x/net",
}

// GoRequires lists those modules at the versions the runtime was tested with, which are
// the ones in rdk's own go.mod. The build program gets the whole project's list. It implements
// kind.GoRequirer.
func (Kind) GoRequires() []emit.GoRequire {
	var out []emit.GoRequire
	for _, p := range goRequires {
		out = append(out, emit.GoRequire{Path: p, Version: ownmod.Version(p)})
	}
	return out
}

// Generate emits the Lambda's entrypoint, the shared runtime package and the
// seeds for the user's handler and types. It implements kind.CodeGen.
func (Kind) Generate(attrs map[string]any, ctx emit.Context, out emit.Emitter) error {
	if ctx.ModulePath == "" {
		// Apply reads go.mod whenever a CodeGen kind is present, so this is
		// a caller bug; failing beats generating imports that cannot resolve.
		return fmt.Errorf("lambda: no Go module path to generate imports from")
	}
	name, _ := attrs["name"].(string)
	in, _ := attrs["input"].(schema.TypeRef)
	output, _ := attrs["output"].(schema.TypeRef)

	d := codeData{ModulePath: ctx.ModulePath, Name: name, Package: strings.ReplaceAll(name, "-", ""), Classification: ctx.Classification}
	// The one package that AWS's types of the input and output are in, or "" if they have none.
	var awsImport string
	var err error
	if d.In, awsImport, err = describe(handlerAlias, in, awsImport); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	if d.Out, awsImport, err = describe(handlerAlias, output, awsImport); err != nil {
		return fmt.Errorf("output: %w", err)
	}
	if strings.HasPrefix(awsImport, ManagedImport) {
		awsImport = path.Join(ctx.ModulePath, awsImport)
	}

	runtimeImport := `"` + path.Join(ctx.ModulePath, "rdk-managed", runtimeDir) + `"`
	// Always aliased: main.go's own identifiers (context, events, handler,
	// lambdaruntime) would clash with a package named after the definition.
	// With an explicit alias the package's own name never enters main.go's
	// scope, whatever the definition is called.
	handlerImport := handlerAlias + ` "` + path.Join(ctx.ModulePath, "handlers", name) + `"`
	base := []string{runtimeImport}
	base = append(base, schemaImports(ctx, in, output)...)
	if awsImport != "" {
		awsImport = strconv.Quote(awsImport)
		base = append(base, awsImport)
	}

	main := d
	main.Imports = sorted(append(slices.Clone(base), handlerImport))
	handler := d
	handler.Imports = sorted(base)

	var except []string
	if ctx.Classification == "" {
		except = append(except, classificationFile)
	}
	if err := emitSource(out, runtimeFS, runtimeDir, runtimeDir, except...); err != nil {
		return err
	}
	if err := ShareBuild(ctx, out); err != nil {
		return err
	}
	if len(ctx.Limits) > 0 {
		if err := generateLimits(d, in, output, awsImport, ctx, out); err != nil {
			return err
		}
	} else if len(ctx.Callers) > 0 {
		called := limitedData{codeData: main, Methods: methodsFor(ctx.Callers)}
		called.Imports = sorted(append(called.Imports, callerImport(ctx)))
		if err := generateCalled(called, out); err != nil {
			return err
		}
	} else {
		if err := emitGo(out.Managed, path.Join("lambda", name, "main.go"), "main.go.tmpl", main); err != nil {
			return err
		}
		if err := emitGo(out.Seed, path.Join("handlers", name, "handler.go"), "handler.go.tmpl", handler); err != nil {
			return err
		}
	}

	// One file per user type, so a type is seeded only when its file is
	// missing; an input and output of the same type share one file.
	seen := map[string]bool{}
	for _, ref := range []struct {
		t    schema.TypeRef
		role string
	}{{in, "the input"}, {output, "the output"}} {
		if ref.t.Type == "" {
			continue
		}
		if seen[ref.t.Type] {
			continue
		}
		seen[ref.t.Type] = true
		role := ref.role
		if in.Type == output.Type {
			role = "the input and output"
		}
		td := struct{ Package, Name, Type, Role string }{d.Package, name, ref.t.Type, role}
		if err := emitGo(out.Seed, path.Join("handlers", name, TypeFileName(ref.t.Type)), "type.go.tmpl", td); err != nil {
			return err
		}
	}
	for _, m := range messagesOf(ctx.Callers) {
		if m.Type == "" {
			continue // a schema's type is rdk's
		}
		td := struct{ Package, Name, Type, Role string }{d.Package, name, m.Type, "a message"}
		if err := emitGo(out.Seed, path.Join("handlers", name, TypeFileName(m.Type)), "message_type.go.tmpl", td); err != nil {
			return err
		}
	}
	return nil
}

// ShareBuild emits the program that builds the project's Lambda functions, for this kind and any other
// whose function rdk writes.
func ShareBuild(ctx emit.Context, out emit.Emitter) error {
	if err := emitSource(out, buildFS, buildDir, buildOut, versionsFile); err != nil {
		return err
	}
	return emitGo(out.Shared, path.Join(buildOut, versionsFile), "versions.go.tmpl", ctx.GoRequires)
}

// schemaImports is the imports of the schemas among some types.
func schemaImports(ctx emit.Context, types ...schema.TypeRef) []string {
	return schema.SchemaImports(path.Join(ctx.ModulePath, "rdk-managed"), types...)
}

// callerImport imports the package that the kind which calls the function makes for it.
func callerImport(ctx emit.Context) string {
	return callerAlias + " " + strconv.Quote(path.Join(ctx.ModulePath, "rdk-managed", ctx.Callers[0].Package))
}

// methodsFor is what the Handler has a method for each of, in words.
func methodsFor(callers []schema.Caller) string {
	switch {
	case len(messagesOf(callers)) > 0:
		return "queues"
	case callers[0].Input == ListenRequest:
		return "channels"
	case callers[0].Input == ScheduleStart:
		return "schedules"
	case callers[0].Input == StepCall:
		return "steps"
	}
	return "calls"
}

// generateCalled emits the main of a function that another definition calls, and seeds its
// Handler. That definition's kind makes the rest (schema.FunctionUse.Package).
func generateCalled(d limitedData, out emit.Emitter) error {
	if err := emitGo(out.Managed, path.Join("lambda", d.Name, "main.go"), "called_main.go.tmpl", d); err != nil {
		return err
	}
	return emitGo(out.Seed, path.Join("handlers", d.Name, "handler.go"), "called_handler.go.tmpl", d)
}

// describe resolves a type reference to how generated code writes it, and
// returns the import that AWS's types need, which is imported if this one is a type of the
// user's. AWS's types of one function are all in one package.
func describe(pkg string, ref schema.TypeRef, imported string) (typeData, string, error) {
	if ref.AWS != "" {
		info, ok := AWSType(ref.AWS)
		if !ok {
			// Parse rejects unknown names; this guards a definition built by hand.
			return typeData{}, "", fmt.Errorf("unknown AWS type %q", ref.AWS)
		}
		if imported != "" && imported != info.ImportPath {
			return typeData{}, "", fmt.Errorf("the AWS type %q is not in the package %s", ref.AWS, imported)
		}
		return typeData{info.GoType, info.GoType, false}, info.ImportPath, nil
	}
	return typeData{ref.Go(""), ref.Go(pkg), ref.Schema != ""}, imported, nil
}

func sorted(s []string) []string {
	sort.Strings(s)
	return s
}

// emitSource copies the non-test source of a package embedded in fsys under
// dir into the shared managed tree at outDir. Tests are left out: they need
// packages the user's module does not otherwise depend on, and they are rdk's
// to run, not the user's. So are the files except.
func emitSource(out emit.Emitter, fsys embed.FS, dir, outDir string, except ...string) error {
	entries, err := fsys.ReadDir(dir) // sorted by name
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), "_test.go") || slices.Contains(except, e.Name()) {
			continue
		}
		b, err := fsys.ReadFile(path.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		if err := out.Shared(path.Join(outDir, e.Name()), b); err != nil {
			return err
		}
	}
	return nil
}

func emitGo(emitFn func(string, []byte) error, p, tmpl string, data any) error {
	b, err := renderGo(tmpl, data)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	return emitFn(p, b)
}

// renderGo executes the named embedded template and runs the result through
// go/format. Unformattable output is an error: it means a template or its data
// is wrong, and shipping it would put a broken file in the user's repo.
func renderGo(tmpl string, data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, tmpl, data); err != nil {
		return nil, fmt.Errorf("render %s: %w", tmpl, err)
	}
	return formatGo(tmpl, buf.Bytes())
}

func formatGo(name string, src []byte) ([]byte, error) {
	b, err := format.Source(src)
	if err != nil {
		return nil, fmt.Errorf("format generated %s: %w", name, err)
	}
	return b, nil
}
