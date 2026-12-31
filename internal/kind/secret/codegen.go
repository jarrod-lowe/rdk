package secret

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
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
//go:embed secretruntime/*.go
var runtimeFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.tmpl"))

const (
	runtimeSource = "secretruntime"
	// runtimeDir is where the runtime goes, below rdk-managed/.
	runtimeDir = "secret"
	// secretsPackage is the package of one function's secrets, below its main, as its limits are.
	secretsPackage = "secrets"
)

// ConsumerGoRequires lists the modules that the code imports, at the versions of rdk's own go.mod.
func (Kind) ConsumerGoRequires() []emit.GoRequire {
	var out []emit.GoRequire
	for _, p := range []string{"github.com/aws/aws-sdk-go-v2", "github.com/aws/aws-sdk-go-v2/service/secretsmanager", "github.com/aws/smithy-go"} {
		out = append(out, emit.GoRequire{Path: p, Version: ownmod.Version(p)})
	}
	return out
}

// secretData is one secret for the template.
type secretData struct{ Name, Description, GoName, Variable string }

// GenerateForConsumer makes the package with which a function reads the secrets that it connects
// to, and once for the project, the runtime.
func (Kind) GenerateForConsumer(function string, targets []emit.Connected, ctx emit.Context, out emit.Emitter) error {
	if ctx.ModulePath == "" {
		return fmt.Errorf("secret: no Go module path to generate imports from")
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
		Function string
		// The import paths of the runtime, and of that of limits, which is empty for a function
		// without them.
		Runtime, Limits string
		Secrets         []secretData
	}{Function: function, Runtime: path.Join(ctx.ModulePath, "rdk-managed", runtimeDir)}
	if ctx.Limited[function] {
		data.Limits = path.Join(ctx.ModulePath, "rdk-managed", "lambdalimits")
	}
	for _, t := range targets {
		description, _ := t.Attrs["description"].(string)
		data.Secrets = append(data.Secrets, secretData{t.Target, strings.Join(strings.Fields(description), " "), schema.GoName(t.Target), lambda.New().DeliveredKey(t.Target, pairKey)})
	}
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, "secrets.go.tmpl", data); err != nil {
		return fmt.Errorf("render secrets.go: %w", err)
	}
	b, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("format generated secrets.go: %w", err)
	}
	return out.Managed(path.Join("lambda", function, secretsPackage, "secrets.go"), b)
}
