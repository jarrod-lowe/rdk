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
	Name, Description, Method, Type string
	functionData
}

// functionData is what the templates have of the function.
type functionData struct {
	Function, Package string
	// The import paths of rdk-managed/queue, of the user's package, and of the function's limits
	// and their runtime. The last two are empty for a function without limits.
	Runtime, Handler, Limits, LimitsRuntime string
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
		if strings.HasSuffix(e.Name(), "_test.go") {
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
		Queues []queueData
		Types  []string // each type of message once
	}{functionData: f}
	for _, attrs := range callers {
		name, _ := attrs["name"].(string)
		description, _ := attrs["description"].(string)
		message, _ := attrs[messageField].(schema.TypeRef)
		q := queueData{name, strings.Join(strings.Fields(description), " "), schema.GoName(name), message.Type, f}
		data.Queues = append(data.Queues, q)
		if !slices.Contains(data.Types, q.Type) {
			data.Types = append(data.Types, q.Type)
		}
		b, err := render("method.go.tmpl", q)
		if err != nil {
			return err
		}
		if err := out.Seed(path.Join("handlers", function, strings.ReplaceAll(name, "-", "_")+"_queue.go"), b); err != nil {
			return err
		}
	}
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
