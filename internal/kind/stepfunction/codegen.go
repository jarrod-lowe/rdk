package stepfunction

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"path"
	"slices"
	"strings"
	"text/template"

	"github.com/jarrod-lowe/rdk/internal/asl"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// stepFS and startFS hold the source of the two runtimes: that of a function that steps call, and that of one
// which starts jobs or answers steps. Each is a real package in rdk's module, so it is compiled and tested there,
// and shipped as it is.
//
//go:embed stepruntime/*.go
var stepFS embed.FS

//go:embed startruntime/*.go
var startFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.tmpl"))

const (
	stepSource  = "stepruntime"
	startSource = "startruntime"
	// Where each runtime goes, below rdk-managed/, the code for each function that steps call, in a directory with
	// the function's name, and that of each step function for its consumers, by the definition's name.
	stepDir    = "step"
	startDir   = "stepfunction"
	stepsDir   = "steps"
	clientsDir = "step-functions"
)

// packageOf is where the code for the steps of one function goes, below rdk-managed/.
func packageOf(function string) string { return path.Join(stepsDir, function) }

// CallGoRequires is nothing: the code needs only the standard library.
func (Kind) CallGoRequires() []emit.GoRequire { return nil }

// ConsumerGoRequires lists the modules that the code of a consumer imports, at the versions of rdk's own go.mod.
func (Kind) ConsumerGoRequires() []emit.GoRequire {
	var out []emit.GoRequire
	for _, p := range []string{"github.com/aws/aws-sdk-go-v2", "github.com/aws/aws-sdk-go-v2/service/sfn"} {
		out = append(out, emit.GoRequire{Path: p, Version: ownmod.Version(p)})
	}
	return out
}

func share(source embed.FS, from, to string, out emit.Emitter) error {
	entries, err := source.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := source.ReadFile(path.Join(from, e.Name()))
		if err != nil {
			return err
		}
		if err := out.Shared(path.Join(to, e.Name()), b); err != nil {
			return err
		}
	}
	return nil
}

// stepData is one step for the templates.
type stepData struct {
	asl.Call
	StepFunction string
	*functionData
}

// Schemas is the imports of the schemas that the method has.
func (s stepData) Schemas() []string { return schema.SchemaImports(s.managed, typesOf(s.Call)...) }

// typesOf is the types that the method of a step has. The function of one that waits does not give the answer.
func typesOf(c asl.Call) []schema.TypeRef {
	if c.Waits {
		return []schema.TypeRef{c.Input}
	}
	return []schema.TypeRef{c.Input, c.Output}
}

// Quoted is the step's name as text in Go.
func (s stepData) Quoted() string { return fmt.Sprintf("%q", s.Step) }

// machineData is one step function with its steps, for the routes.
type machineData struct {
	Name  string
	Steps []stepData
}

// functionData is what the templates have of the function.
type functionData struct {
	Function, Package string
	// The import paths of rdk-managed/step and of the user's package.
	Runtime, Handler string
	// Schemas is the imports of the schemas that the steps of the function have.
	Schemas  []string
	managed  string
	Machines []machineData
}

// Own says that a step takes or gives a type of the user's.
func (f functionData) Own() bool {
	return f.has(func(s stepData) bool { return s.Input.Type != "" || !s.Waits && s.Output.Type != "" })
}

// Fills says that the result of a step has a schema.
func (f functionData) Fills() bool {
	return f.has(func(s stepData) bool { return !s.Waits && s.Output.Schema != "" })
}

func (f functionData) has(is func(stepData) bool) bool {
	return slices.ContainsFunc(f.Machines, func(m machineData) bool { return slices.ContainsFunc(m.Steps, is) })
}

// typeData is one of the user's types, with the step that is the first to need it.
type typeData struct {
	Type, Role, Package, Step, StepFunction string
}

// GenerateCalls makes the package with which the function's main hands each step to a method of the user's
// Handler. Once, it makes a file for each method, and one for each type. The types of the answers that steps wait
// for are in a package of their own, as the functions that answer need them. The type Handler and the main are the
// lambda kind's.
func (Kind) GenerateCalls(function string, callers []map[string]any, ctx emit.Context, out emit.Emitter) error {
	if ctx.ModulePath == "" {
		return fmt.Errorf("stepfunction: no Go module path to generate imports from")
	}
	if err := share(stepFS, stepSource, stepDir, out); err != nil {
		return err
	}
	f := &functionData{Function: function, Package: strings.ReplaceAll(function, "-", ""),
		Runtime: path.Join(ctx.ModulePath, "rdk-managed", stepDir), Handler: path.Join(ctx.ModulePath, "handlers", function),
		managed: path.Join(ctx.ModulePath, "rdk-managed")}
	var types []schema.TypeRef
	for _, attrs := range callers {
		for _, c := range callsOf(attrs) {
			if c.Function == function {
				types = append(types, typesOf(c)...)
			}
		}
	}
	f.Schemas = schema.SchemaImports(f.managed, types...)
	seeded := map[string]bool{}
	seedType := func(dir string, t typeData) error {
		file := path.Join("handlers", dir, lambda.TypeFileName(t.Type))
		if t.Type == "" || seeded[file] { // a schema's type is rdk's
			return nil
		}
		seeded[file] = true
		return emitGo(out.Seed, file, "type.go.tmpl", t)
	}
	done := map[string]bool{}
	for _, attrs := range callers {
		name := textOf(attrs, "name")
		if done[name] { // a caller is one step, and its definition can have several
			continue
		}
		done[name] = true
		m := machineData{Name: name}
		for _, c := range callsOf(attrs) {
			if c.Function != function {
				continue
			}
			s := stepData{c, name, f}
			m.Steps = append(m.Steps, s)
			if err := emitGo(out.Seed, path.Join("handlers", function, lambda.SnakeCase(c.Method)+"_step.go"), "method.go.tmpl", s); err != nil {
				return err
			}
			if err := seedType(function, typeData{c.Input.Type, "what a step gives the function", f.Package, c.Step, name}); err != nil {
				return err
			}
			if c.Waits {
				continue // see GenerateForAll
			}
			if err := seedType(function, typeData{c.Output.Type, "the result of a step", f.Package, c.Step, name}); err != nil {
				return err
			}
		}
		f.Machines = append(f.Machines, m)
	}
	return emitGo(out.Managed, path.Join(packageOf(function), "steps.go"), "steps.go.tmpl", f)
}

// GenerateForAll makes the types of the answers that the definition's steps wait for.
func (Kind) GenerateForAll(attrs map[string]any, out emit.Emitter) error {
	name := textOf(attrs, "name")
	var done []string
	for _, c := range waitingOf(attrs) {
		if c.Output.Type == "" || slices.Contains(done, c.Output.Type) {
			continue
		}
		done = append(done, c.Output.Type)
		t := typeData{c.Output.Type, "the answer that a step waits for", packageName(name), c.Step, name}
		if err := emitGo(out.Seed, path.Join("handlers", name, lambda.TypeFileName(c.Output.Type)), "type.go.tmpl", t); err != nil {
			return err
		}
	}
	return nil
}

// GenerateForConsumer makes the package with which functions start the jobs of each step function, and answer its
// steps. It is the same for all of them.
func (Kind) GenerateForConsumer(_ string, targets []emit.Connected, ctx emit.Context, out emit.Emitter) error {
	if ctx.ModulePath == "" {
		return fmt.Errorf("stepfunction: no Go module path to generate imports from")
	}
	if err := share(startFS, startSource, startDir, out); err != nil {
		return err
	}
	for _, t := range targets {
		data := struct {
			Name, Description, Package, Prefix, Runtime, Answers string
			Schemas                                              []string
			Express                                              bool
			Waiting                                              []asl.Call
			Types                                                []string // the user's own
		}{Name: t.Target, Description: strings.Join(strings.Fields(textOf(t.Attrs, "description")), " "), Package: packageName(t.Target),
			Prefix:  strings.TrimSuffix(lambda.New().DeliveredKey(t.Target, arnKey), "_"+strings.ToUpper(arnKey)),
			Runtime: path.Join(ctx.ModulePath, "rdk-managed", startDir), Answers: path.Join(ctx.ModulePath, "handlers", t.Target), Express: isExpress(t.Attrs)}
		var schemas []schema.TypeRef
		for _, c := range waitingOf(t.Attrs) {
			data.Waiting = append(data.Waiting, c)
			if c.Output.Schema != "" {
				schemas = append(schemas, c.Output)
			} else if !slices.Contains(data.Types, c.Output.Type) {
				data.Types = append(data.Types, c.Output.Type)
			}
		}
		data.Schemas = schema.SchemaImports(path.Join(ctx.ModulePath, "rdk-managed"), schemas...)
		if err := emitGo(out.Shared, path.Join(clientsDir, t.Target, "client.go"), "client.go.tmpl", data); err != nil {
			return err
		}
	}
	return nil
}

func emitGo(emitFn func(string, []byte) error, p, tmpl string, data any) error {
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, tmpl, data); err != nil {
		return fmt.Errorf("render %s: %w", tmpl, err)
	}
	b, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("format generated %s: %w", tmpl, err)
	}
	return emitFn(p, b)
}
