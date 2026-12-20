// Package lambda is the lambda resource kind: a Go function on the
// provided.al2023 arm64 runtime, with its role, log group and tracing. It owns
// its schema, its Terraform module (embedded below) and its
// definition->module-input mapping. Generating the Go code is a later step.
package lambda

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"unicode"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

const (
	defaultMemoryMB       = 128
	defaultTimeoutSeconds = 10
)

// Kind is the lambda resource kind.
type Kind struct {
	module fs.FS
}

// New returns the lambda kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "lambda" }

func intp(n int) *int { return &n }

// Schema returns the lambda kind's field metadata.
func (Kind) Schema() schema.Kind {
	choices := AWSTypeNames()
	return schema.Kind{
		Name:        "lambda",
		Description: "A Go Lambda function (arm64, provided.al2023) with its IAM role, log group and tracing.",
		Validate:    validateTypes,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; becomes the function name until naming policy lands, and the Terraform module label always.",
				Example:     "thumbnailer"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this function does; feeds generated documentation.",
				Example:     "Makes thumbnails of uploaded images"},
			{Name: "input", Type: schema.TypeRefType, Required: true, Choices: choices,
				Description: "The Go type the handler receives: { aws: <Name> } for a known AWS type, or { type: <Name> } for one of your own, which rdk seeds once.",
				Example:     "{ type: ResizeRequest }"},
			{Name: "output", Type: schema.TypeRefType, Required: true, Choices: choices,
				Description: "The Go type the handler returns: { aws: <Name> } for a known AWS type, or { type: <Name> } for one of your own, which rdk seeds once.",
				Example:     "{ aws: APIGatewayV2HTTPResponse }"},
			{Name: "memory_mb", Type: schema.IntType, Min: intp(128), Max: intp(10240),
				Description: fmt.Sprintf("Memory in MB, which also scales CPU. Default %d.", defaultMemoryMB),
				Example:     "256"},
			{Name: "timeout_seconds", Type: schema.IntType, Min: intp(1), Max: intp(900),
				Description: fmt.Sprintf("Longest a single invocation may run, in seconds. Default %d.", defaultTimeoutSeconds),
				Example:     "30"},
		},
	}
}

// handlerSeed is the snake-case name of the seeded handler.go; a user type
// that maps to it would find the file present, skip its seed, and leave a
// compile error in user code.
const handlerSeed = "handler"

// validateTypes rejects user types whose seed files would collide: one named
// like the seeded handler, or an input and an output that are different types
// but share a file name. It is the kind's schema.Kind.Validate hook, so parse
// stays kind-agnostic. It runs after field validation, so input and output
// are known to be TypeRefs.
func validateTypes(attrs map[string]any) *schema.FieldError {
	in, _ := attrs["input"].(schema.TypeRef)
	out, _ := attrs["output"].(schema.TypeRef)
	for _, f := range []struct {
		field string
		ref   schema.TypeRef
	}{{"input", in}, {"output", out}} {
		if f.ref.Type != "" && SnakeCase(f.ref.Type) == handlerSeed {
			return &schema.FieldError{
				Code:    diag.CodeBadTypeRef,
				Field:   f.field,
				Summary: fmt.Sprintf("field %q names type %q, whose seed file would be handler.go, which holds the handler itself", f.field, f.ref.Type),
				Hint:    "rename the type so it does not read as \"handler\" in snake case, e.g. ResizeRequest",
			}
		}
	}
	if in.Type != "" && out.Type != "" && in.Type != out.Type && SnakeCase(in.Type) == SnakeCase(out.Type) {
		return &schema.FieldError{
			Code:    diag.CodeBadTypeRef,
			Field:   "output",
			Summary: fmt.Sprintf("input type %q and output type %q would both be seeded into %s.go", in.Type, out.Type, SnakeCase(in.Type)),
			Hint:    "rename one of them so the two differ in more than capitalisation",
		}
	}
	return nil
}

// SnakeCase turns an exported Go identifier into the snake-case file name
// rdk seeds its type under: ResizeRequest -> resize_request, HTTPRequest ->
// http_request, S3Object -> s3_object. A word boundary is a lower-case letter
// or digit followed by a capital, or the last capital of an acronym followed
// by a lower-case letter.
func SnakeCase(name string) string {
	rs := []rune(name)
	var b strings.Builder
	for i, r := range rs {
		if unicode.IsUpper(r) && i > 0 {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs, applying the defaults for
// the optional fields. input and output are deliberately absent: they matter
// only to code generation. zip_path is an rdk-emitted Terraform expression
// (DD-12 forbids them in user strings, not in rdk's own output); the build
// step writes the zip there, two levels up from the generated terraform/
// directory. It returns a fresh map.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	name, _ := attrs["name"].(string)
	inputs := map[string]any{
		"name":            name,
		"description":     attrs["description"],
		"memory_mb":       defaultMemoryMB,
		"timeout_seconds": defaultTimeoutSeconds,
		"zip_path":        "${path.root}/../../.rdk/build/" + name + ".zip",
	}
	if v, ok := attrs["memory_mb"]; ok {
		inputs["memory_mb"] = v
	}
	if v, ok := attrs["timeout_seconds"]; ok {
		inputs["timeout_seconds"] = v
	}
	return inputs, nil
}
