package liveupdates

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"go/token"
	"path"
	"strings"
	"text/template"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// runtimeFS holds the source of the runtime. It is a real package in rdk's module, so it is
// compiled and tested there, and shipped as it is.
//
//go:embed liveruntime/*.go
var runtimeFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.tmpl"))

const (
	runtimeSource = "liveruntime"
	// runtimeDir is where the runtime goes, below rdk-managed/. checksDir is for the code of each
	// function that decides who may listen, in a directory with the function's name, and
	// clientsDir for the code with which functions send, by the definition's name.
	runtimeDir = "live"
	checksDir  = "channels"
	clientsDir = "live-updates"
)

// checkPackage is where the code for the function goes, below rdk-managed/.
func checkPackage(function string) string { return path.Join(checksDir, function) }

// CallGoRequires lists the modules that the code imports, at the versions of rdk's own go.mod.
func (Kind) CallGoRequires() []emit.GoRequire {
	const sdk = "github.com/aws/aws-sdk-go-v2"
	return []emit.GoRequire{{Path: sdk, Version: ownmod.Version(sdk)}}
}

// channelData is one channel for the templates.
type channelData struct {
	Name, Description, Method string
	Type                      schema.TypeRef
	Values                    []valueData
	*codeData
}

// Of is the name of the definition that the channel is of.
func (c channelData) Of() string { return c.codeData.Name }

// Comment has the parts of the channel's name after the start.
func (c channelData) Comment() string {
	out := c.Name
	for _, v := range c.Values {
		out += "/<" + v.Name + ">"
	}
	return out
}

// valueData is one value of a channel: its name in the definition, the field that has it, and
// the parameter for it.
type valueData struct{ Name, Field, Parameter string }

// codeData is what the templates have of the definition.
type codeData struct {
	Name, Description, Prefix string
	// Package is that of the client and of the messages' types, Function the function's name, and
	// HandlerPackage its package.
	Package, Function, HandlerPackage string
	// The import paths of rdk-managed/live, of the generated package for the function, of the
	// messages' types, and of the function's limits and their runtime. The last two are empty for
	// a function without limits.
	Runtime, Check, Messages, Limits, LimitsRuntime string
	Channels                                        []channelData
	// Types is each type of message of the user's, once. Schemas is the imports of the schemas, if a
	// message is of one.
	Types   []string
	Schemas []string
}

// GenerateCalls makes the package with which the function's main hands each request to listen to a
// method of the user's Handler, and the client with which functions send. Once, it makes a file for
// each method, and one for each type of message. Those types are in a package of their own, as
// the functions that send need them, and the one that decides does not. The type Handler and the main are
// the lambda kind's.
func (Kind) GenerateCalls(function string, callers []map[string]any, ctx emit.Context, out emit.Emitter) error {
	if len(callers) != 1 {
		return fmt.Errorf("live-updates: %d definitions name the function %q, and it can belong to one", len(callers), function)
	}
	if ctx.ModulePath == "" {
		return fmt.Errorf("live-updates: no Go module path to generate imports from")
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

	attrs := callers[0]
	name := textOf(attrs, "name")
	managed := func(dir ...string) string {
		return path.Join(append([]string{ctx.ModulePath, "rdk-managed"}, dir...)...)
	}
	d := &codeData{Name: name, Description: oneLine(textOf(attrs, "description")), Prefix: strings.ToUpper(strings.ReplaceAll(name, "-", "_")),
		Package: packageName(name), Function: function, HandlerPackage: strings.ReplaceAll(function, "-", ""),
		Runtime: managed(runtimeDir), Check: managed(checkPackage(function)), Messages: path.Join(ctx.ModulePath, "handlers", name)}
	if ctx.Limited[function] {
		d.Limits, d.LimitsRuntime = managed("lambda", function, "limits"), managed("lambdalimits")
	}
	seen := map[string]bool{}
	var schemas []schema.TypeRef
	for _, c := range channelsOf(attrs) {
		data := channelData{c.name, oneLine(c.description), schema.GoName(c.name), c.message, nil, d}
		for _, v := range c.values {
			data.Values = append(data.Values, valueData{v, schema.GoName(v), c.parameter(v)})
		}
		d.Channels = append(d.Channels, data)
		if err := emitGo(out.Seed, path.Join("handlers", function, strings.ReplaceAll(c.name, "-", "_")+"_channel.go"), "method.go.tmpl", data); err != nil {
			return err
		}
		if c.message.Schema != "" {
			schemas = append(schemas, c.message)
			continue
		}
		if seen[c.message.Type] {
			continue
		}
		seen[c.message.Type] = true
		d.Types = append(d.Types, c.message.Type)
		if err := emitGo(out.Seed, path.Join("handlers", name, lambda.TypeFileName(c.message.Type)), "message.go.tmpl", data); err != nil {
			return err
		}
	}
	if err := emitGo(out.Managed, path.Join(checkPackage(function), "channels.go"), "channels.go.tmpl", d); err != nil {
		return err
	}
	d.Schemas = schema.SchemaImports(managed(), schemas...)
	return emitGo(out.Managed, path.Join(clientsDir, name, "client.go"), "client.go.tmpl", d)
}

// parameter is a value's name as a parameter in Go, which is none of the method's own names, and not that of a package
// that the method uses.
func (c channel) parameter(value string) string {
	name := schema.GoName(value)
	name = strings.ToLower(name[:1]) + name[1:]
	if token.IsKeyword(name) || name == "ctx" || name == "message" || name == "c" || name == "string" || name == "error" || c.message.Schema != "" && strings.HasPrefix(c.message.Go(""), name+".") {
		name += "Value"
	}
	return name
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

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
