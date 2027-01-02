package queue

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"path"
	"slices"
	"strings"
	"text/template"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// runtimeFS holds the source of the runtime. It is a real package in rdk's module, so it is
// compiled and tested there, and shipped as it is.
//
//go:embed queueruntime/*.go
var runtimeFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.tmpl"))

const (
	runtimeSource = "queueruntime"
	// runtimeDir is where the runtime goes, below rdk-managed/, and queuesDir the code for each
	// function, in a directory with the function's name.
	runtimeDir = "queue"
	queuesDir  = "queues"
	// severalFile is the file of the runtime that is only for functions with a queue whose messages are of several schemas.
	severalFile = "several.go"
)

// packageOf is where the code for one function's queues goes, below rdk-managed/.
func packageOf(function string) string { return path.Join(queuesDir, function) }

// CallGoRequires lists the modules that the code imports, at the versions of rdk's own go.mod.
func (Kind) CallGoRequires() []emit.GoRequire {
	var out []emit.GoRequire
	for _, p := range []string{"github.com/aws/aws-lambda-go", "github.com/aws/aws-sdk-go-v2", "github.com/aws/aws-sdk-go-v2/service/sqs"} {
		out = append(out, emit.GoRequire{Path: p, Version: ownmod.Version(p)})
	}
	return out
}

// queueData is one queue for the templates.
type queueData struct {
	Name string
	// Field is what tells several schemas apart, or "" if the queue has one method.
	Field   string
	Methods []methodData
}

// methodData is one method for the templates, with the value of the queue's Field that it is for, as text.
type methodData struct {
	Name, Description, Method, Value string
	Type                             schema.TypeRef
	functionData
}

// Reader is the variable with what reads the limits' values from a message of this type.
func (m methodData) Reader() string { return reader(m.Type) }

func reader(t schema.TypeRef) string {
	if t.Schema != "" {
		// The package's name ends where the schema's begins, with a capital letter, so no two schemas have the same.
		source, own := schema.SplitSchema(t.Schema)
		return schema.SchemaPackage(source) + schema.GoName(own)
	}
	return "read" + t.Type
}

// functionData is what the templates have of the function.
type functionData struct {
	Function, Package string
	// The import paths of rdk-managed/queue, of the user's package, and of the function's limits
	// and their runtime. The last two are empty for a function without limits.
	Runtime, Handler, Limits, LimitsRuntime string
	// Schemas is the imports of the types of the schemas that the queues have.
	Schemas []string
}

// GenerateCalls makes the package with which the function's main hands each message to a method
// of the user's Handler, and once, a file for each method. The type Handler, the types of the
// messages and the main are the lambda kind's.
func (Kind) GenerateCalls(function string, callers []map[string]any, ctx emit.Context, out emit.Emitter) error {
	if ctx.ModulePath == "" {
		return fmt.Errorf("queue: no Go module path to generate imports from")
	}
	entries, err := runtimeFS.ReadDir(runtimeSource)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "_test.go") || e.Name() == severalFile && !slices.ContainsFunc(callers, func(attrs map[string]any) bool { return len(methodsOf(attrs)) > 1 }) {
			continue
		}
		b, err := runtimeFS.ReadFile(path.Join(runtimeSource, e.Name()))
		if err != nil {
			return err
		}
		if err := out.Shared(path.Join(runtimeDir, e.Name()), b); err != nil {
			return err
		}
	}

	managed := func(dir ...string) string {
		return path.Join(append([]string{ctx.ModulePath, "rdk-managed"}, dir...)...)
	}
	f := functionData{Function: function, Package: strings.ReplaceAll(function, "-", ""), Runtime: managed(runtimeDir), Handler: path.Join(ctx.ModulePath, "handlers", function)}
	if ctx.Limited[function] {
		f.Limits, f.LimitsRuntime = managed("lambda", function, "limits"), managed("lambdalimits")
	}
	data := struct {
		functionData
		Queues  []queueData
		Readers []methodData // one for each type of message
		// Own says that one of those is the user's, and Several that a queue has several.
		Own, Several bool
	}{functionData: f}
	done := map[string]bool{}
	var types []schema.TypeRef
	for _, attrs := range callers {
		name, _ := attrs["name"].(string)
		if done[name] { // a caller is one schema, and a queue can have several
			continue
		}
		done[name] = true
		description, _ := attrs["description"].(string)
		q := queueData{Name: name}
		methods := methodsOf(attrs)
		var values []string
		if len(methods) > 1 {
			var names []string
			for _, m := range methods {
				names = append(names, m.message.Schema)
			}
			if ctx.ToldApart != nil {
				q.Field, values, _ = ctx.ToldApart(names)
			}
			if len(values) != len(methods) {
				return fmt.Errorf("queue: internal error: nothing tells the schemas of %q apart", name)
			}
		}
		for i, m := range methods {
			of := f
			if m.message.Schema != "" {
				of.Schemas = schema.SchemaImports(managed(), m.message)
				types = append(types, m.message)
			} else {
				data.Own = true
			}
			d := methodData{name, strings.Join(strings.Fields(description), " "), m.name, "", m.message, of}
			if values != nil {
				d.Value = values[i]
			}
			q.Methods = append(q.Methods, d)
			if !slices.ContainsFunc(data.Readers, func(o methodData) bool { return o.Type == d.Type }) {
				data.Readers = append(data.Readers, d)
			}
			b, err := render("method.go.tmpl", d)
			if err != nil {
				return err
			}
			if err := out.Seed(path.Join("handlers", function, m.file+"_queue.go"), b); err != nil {
				return err
			}
		}
		data.Several = data.Several || len(methods) > 1
		data.Queues = append(data.Queues, q)
	}
	data.Schemas = schema.SchemaImports(managed(), types...)
	b, err := render("queues.go.tmpl", data)
	if err != nil {
		return err
	}
	return out.Managed(path.Join(packageOf(function), "queues.go"), b)
}

func render(name string, data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, name, data); err != nil {
		return nil, fmt.Errorf("render %s: %w", name, err)
	}
	b, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("format generated %s: %w", name, err)
	}
	return b, nil
}
