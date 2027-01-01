package openapi

import (
	"embed"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// oasFS holds the OpenAPI Initiative's own JSON Schemas for its documents, as they are in
// the tag 3.1.1 of github.com/OAI/OpenAPI-Specification, under its Apache-2.0 licence.
// They are in rdk so that nothing is fetched. Do not edit them: take newer ones.
//
//go:embed oas/*.yaml
var oasFS embed.FS

var oasFiles = map[string]string{
	"https://spec.openapis.org/oas/3.0/schema/2021-09-28":      "oas/3.0-schema.yaml",
	"https://spec.openapis.org/oas/3.1/schema/2022-10-07":      "oas/3.1-schema.yaml",
	"https://spec.openapis.org/oas/3.1/schema-base/2022-10-07": "oas/3.1-schema-base.yaml",
	"https://spec.openapis.org/oas/3.1/dialect/base":           "oas/3.1-dialect.yaml",
	"https://spec.openapis.org/oas/3.1/meta/base":              "oas/3.1-meta.yaml",
}

var (
	schema30 = sync.OnceValue(func() *jsonschema.Schema {
		return compileOAS("https://spec.openapis.org/oas/3.0/schema/2021-09-28")
	})
	schema31 = sync.OnceValue(func() *jsonschema.Schema {
		return compileOAS("https://spec.openapis.org/oas/3.1/schema-base/2022-10-07")
	})
)

// noLoader refuses every schema that is not built in, so that a $ref can never make the
// library open a file or the network.
type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("%s is not built into rdk", url)
}

func compileOAS(url string) *jsonschema.Schema {
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	c.AssertFormat()
	for u, file := range oasFiles {
		raw, err := oasFS.ReadFile(file)
		if err != nil {
			panic("openapi: " + err.Error()) // unreachable: it is embedded
		}
		n, err := readYAML(raw)
		if err != nil {
			panic("openapi: " + file + ": " + err.Error()) // unreachable: a test compiles both
		}
		if err := c.AddResource(u, n.value()); err != nil {
			panic("openapi: " + err.Error())
		}
	}
	return c.MustCompile(url)
}

// structure checks the document against the specification's own schema.
func (r *reader) structure() {
	schema := schema30()
	if r.v31 {
		schema = schema31()
	}
	r.validate(schema, r.root.value(), func(tokens []string) *node {
		n, _ := r.root.at(tokens)
		return n
	})

	// The schemas take AWS's x-amazon-apigateway-any-method for an extension, and do not
	// look at the operation in it. So look at it as if it were a get.
	paths := map[string]any{}
	for _, item := range r.pathItems() {
		if op := item.get(anyMethodKey); op != nil {
			paths[item.key] = map[string]any{"get": op.value()}
		}
	}
	if len(paths) == 0 {
		return
	}
	only := map[string]any{
		"openapi": r.root.get("openapi").value(),
		"info":    map[string]any{"title": "", "version": ""},
		"paths":   paths,
	}
	r.validate(schema, only, func(tokens []string) *node {
		n := r.root
		for _, item := range r.pathItems() {
			if len(tokens) > 2 && item.key == tokens[1] {
				n, _ = item.get(anyMethodKey).at(tokens[3:])
			}
		}
		return n
	})
}

func (r *reader) validate(schema *jsonschema.Schema, instance any, at func([]string) *node) {
	defer func() {
		// The library is not ours. A document must not be able to stop rdk with a stack trace.
		if p := recover(); p != nil {
			r.report(r.root, RuleStructure, "the document cannot be checked against "+r.specification(), "look for an unusual value, and remove it")
		}
	}()
	err := schema.Validate(instance)
	if err == nil {
		return
	}
	v, ok := err.(*jsonschema.ValidationError) //nolint:errorlint // the library returns it as it is
	if !ok {
		r.report(r.root, RuleStructure, "the document cannot be checked: "+err.Error(), "")
		return
	}
	for _, f := range causes(v) {
		n := at(f.InstanceLocation)
		summary, hint := describe(f, n)
		hint = strings.ReplaceAll(hint, openAPISpecification, r.specification())
		r.structural = append(r.structural, n)
		r.report(n, RuleStructure, summary, hint)
	}
}

// causes finds the errors that a person has to correct. Where the schema has a choice, an
// error has the failures of every one of its branches, and all but one are noise.
func causes(e *jsonschema.ValidationError) []*jsonschema.ValidationError {
	if len(e.Causes) == 0 {
		return []*jsonschema.ValidationError{e}
	}
	switch e.ErrorKind.(type) {
	case *kind.OneOf, *kind.AnyOf:
	default:
		var out []*jsonschema.ValidationError
		for _, c := range e.Causes {
			out = append(out, causes(c)...)
		}
		return out
	}
	var branches [][]*jsonschema.ValidationError
	for _, c := range e.Causes {
		branches = append(branches, causes(c))
	}
	// A branch that is clearly another thing than what the author wrote: a reference with
	// no $ref, a parameter of another place, or a value of another type.
	fitting := slices.DeleteFunc(slices.Clone(branches), func(b []*jsonschema.ValidationError) bool {
		return slices.ContainsFunc(b, func(leaf *jsonschema.ValidationError) bool {
			at := leaf.InstanceLocation
			switch k := leaf.ErrorKind.(type) {
			case *kind.Required:
				return slices.Equal(k.Missing, []string{"$ref"})
			case *kind.Type:
				return len(at) == len(e.InstanceLocation)
			case *kind.Enum, *kind.Const:
				return len(at) == len(e.InstanceLocation)+1 && slices.Contains([]string{"in", "type", "scheme"}, at[len(at)-1])
			}
			return false
		})
	})
	if len(fitting) == 0 {
		fitting = branches
	}
	return slices.MinFunc(fitting, func(a, b []*jsonschema.ValidationError) int { return len(a) - len(b) })
}

var english = message.NewPrinter(language.English)

// describe says in words what is wrong at n.
func describe(e *jsonschema.ValidationError, n *node) (summary, hint string) {
	const spec = "see " + openAPISpecification + " for what can be here"
	switch k := e.ErrorKind.(type) {
	case *kind.Required:
		return "there is no " + quotedList(k.Missing), "add it"
	case *kind.AdditionalProperties:
		return "OpenAPI has no field " + quotedList(k.Properties) + " here", "correct the name, or remove it; a field of your own begins with x-"
	case *kind.FalseSchema:
		return fmt.Sprintf("OpenAPI has no field %q here", n.key), "correct the name, or remove it; a field of your own begins with x-"
	case *kind.Type:
		return fmt.Sprintf("this has to be %s, and is %s", strings.Join(k.Want, " or "), k.Got), "correct the value"
	case *kind.Enum:
		var want []string
		for _, w := range k.Want {
			want = append(want, fmt.Sprint(w))
		}
		return "this has to be one of " + strings.Join(want, ", "), "correct the value"
	case *kind.Const:
		return fmt.Sprintf("this has to be %v", k.Want), "correct the value"
	case *kind.PropertyNames:
		return fmt.Sprintf("the name %q is not allowed here", k.Property), "use letters, digits, dots, dashes and underscores"
	case *kind.Format:
		return "this is not a valid " + k.Want, "correct the value"
	case *kind.Not:
		return "these fields cannot be together", spec
	}
	return e.ErrorKind.LocalizedString(english), spec
}

func quotedList(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(out, ", ")
}
