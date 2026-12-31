package schedule

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"path"
	"strings"
	"text/template"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// runtimeFS holds the source of the runtime. It is a real package in rdk's module, so it is
// compiled and tested there, and shipped as it is.
//
//go:embed scheduleruntime/*.go
var runtimeFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.tmpl"))

const (
	runtimeSource = "scheduleruntime"
	// runtimeDir is where the runtime goes, below rdk-managed/, and schedulesDir the code for each
	// function, in a directory with the function's name.
	runtimeDir   = "schedule"
	schedulesDir = "schedules"
)

// CallGoRequires is nothing: the code needs only the standard library.
func (Kind) CallGoRequires() []emit.GoRequire { return nil }

// scheduleData is one schedule for the templates.
type scheduleData struct {
	Name, Description, Method string
	Package, Runtime          string
}

// GenerateCalls makes the package with which the function's main hands each run to a method of the user's
// Handler, and once, a file for each method. The type Handler and the main are the lambda kind's.
func (Kind) GenerateCalls(function string, callers []map[string]any, ctx emit.Context, out emit.Emitter) error {
	if ctx.ModulePath == "" {
		return fmt.Errorf("schedule: no Go module path to generate imports from")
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
	data := struct {
		Function, Runtime string
		Schedules         []scheduleData
	}{Function: function, Runtime: path.Join(ctx.ModulePath, "rdk-managed", runtimeDir)}
	for _, attrs := range callers {
		name, _ := attrs["name"].(string)
		description, _ := attrs["description"].(string)
		s := scheduleData{name, strings.Join(strings.Fields(description), " "), schema.GoName(name), strings.ReplaceAll(function, "-", ""), data.Runtime}
		data.Schedules = append(data.Schedules, s)
		b, err := render("method.go.tmpl", s)
		if err != nil {
			return err
		}
		if err := out.Seed(path.Join("handlers", function, strings.ReplaceAll(name, "-", "_")+"_schedule.go"), b); err != nil {
			return err
		}
	}
	b, err := render("schedules.go.tmpl", data)
	if err != nil {
		return err
	}
	return out.Managed(path.Join(packageOf(function), "schedules.go"), b)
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
