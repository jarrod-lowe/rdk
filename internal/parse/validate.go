package parse

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// validateFields checks a decoded definition's fields against its kind's
// schema and returns the attrs a kind receives: strings as-is, integers as
// int and type references as schema.TypeRef. It is separate from parseFile so
// the field rules can be tested against a schema literal, without the kind
// registry.
func validateFields(file, kindName string, k schema.Kind, doc map[string]any) (map[string]any, error) {
	// Sorted, not map order: with two unknown fields, Go's randomised map
	// iteration would report a different one each run, so identical input
	// would produce different diagnostics (rule 1).
	keys := make([]string, 0, len(doc))
	for key := range doc {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	attrs := map[string]any{}
	for _, key := range keys {
		if key == "kind" {
			continue
		}
		val := doc[key]
		if _, ok := k.Field(key); !ok {
			valid := fieldNames(k)
			return nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeUnknownField,
				File:    file,
				Field:   key,
				Summary: fmt.Sprintf("unknown field %q for kind %q%s", key, kindName, didYouMean(key, valid)),
				Hint:    "valid fields: " + strings.Join(valid, ", "),
			})
		}
		attrs[key] = val
	}
	for _, f := range k.Fields {
		if f.Required {
			if _, present := attrs[f.Name]; !present {
				return nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeMissingField,
					File:    file,
					Field:   f.Name,
					Summary: fmt.Sprintf("kind %q has required field %q — %s", kindName, f.Name, f.Description),
					Hint:    "example: " + f.Example,
				})
			}
		}

		v, present := attrs[f.Name]
		if !present {
			continue
		}
		// An explicit case per type, with a default that fails, so a FieldType
		// added later cannot pass through unvalidated.
		switch f.Type {
		case schema.IntType:
			n, err := parseInt(file, f, v)
			if err != nil {
				return nil, err
			}
			attrs[f.Name] = n
		case schema.TypeRefType:
			ref, err := parseTypeRef(file, f, v)
			if err != nil {
				return nil, err
			}
			attrs[f.Name] = ref
		case schema.StringType, schema.IdentifierType:
			if err := checkString(file, f, v); err != nil {
				return nil, err
			}
		default:
			return nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeInternal,
				File:    file,
				Field:   f.Name,
				Summary: fmt.Sprintf("field %q has type %q, which parse does not know how to validate", f.Name, f.Type),
				Hint:    "this is an rdk bug: report it",
			})
		}
	}
	// After every field is valid, so the hook sees normalised attrs (ints as
	// int, type references as schema.TypeRef) and never has to re-check them.
	if k.Validate != nil {
		if fe := k.Validate(attrs); fe != nil {
			// A hook's code is a string, so nothing at compile time stops a
			// kind inventing one that docs/errors.md does not describe.
			if !diag.Known(fe.Code) {
				return nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeInternal,
					File:    file,
					Field:   fe.Field,
					Summary: fmt.Sprintf("kind %q's validation reported unregistered error code %q: %s", kindName, fe.Code, fe.Summary),
					Hint:    "this is an rdk bug: report it",
				})
			}
			return nil, diag.New(diag.Diagnostic{
				Code:    fe.Code,
				File:    file,
				Field:   fe.Field,
				Summary: fe.Summary,
				Hint:    fe.Hint,
			})
		}
	}
	return attrs, nil
}

// checkString applies the string and identifier rules to a StringType or
// IdentifierType value.
func checkString(file string, f schema.Field, v any) error {
	s, isStr := v.(string)
	if !isStr {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotString,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be a string, got %s", f.Name, yamlType(v)),
			Hint:    "example: " + f.Example,
		})
	}
	switch f.Type {
	case schema.IdentifierType:
		// The pattern itself excludes "", so a blank or whitespace-only
		// value is reported as an illegal identifier rather than as a
		// separate empty-field case — one diagnostic, not two disagreeing
		// ones for the same field.
		if !identifierPattern.MatchString(s) {
			return diag.New(diag.Diagnostic{
				Code:    diag.CodeFieldNotIdentifier,
				File:    file,
				Field:   f.Name,
				Summary: fmt.Sprintf("field %q must be a Terraform identifier: %q", f.Name, s),
				Hint:    "start with a letter or underscore; letters, digits, underscores and dashes only",
			})
		}
	case schema.StringType:
		// DD-12: a definition names values and never computes them.
		// Terraform reads "${" and "%{" in any JSON string argument
		// as template syntax, and JSON encoding does not escape
		// them, so a value carrying either would be evaluated, not
		// kept as text. Terraform's own "$${" escape is rejected too:
		// accepting it would make authors learn the target's quoting.
		if strings.Contains(s, "${") || strings.Contains(s, "%{") {
			return diag.New(diag.Diagnostic{
				Code:    diag.CodeTemplateSyntax,
				File:    file,
				Field:   f.Name,
				Summary: fmt.Sprintf("field %q contains Terraform template syntax (\"${\" or \"%%{\"), which would be evaluated rather than kept as text: %q", f.Name, s),
				Hint:    "reword it without \"${\" or \"%{\"; definitions hold plain values, never expressions",
			})
		}
		if f.MaxLen > 0 && utf8.RuneCountInString(s) > f.MaxLen {
			return diag.New(diag.Diagnostic{
				Code:    diag.CodeStringTooLong,
				File:    file,
				Field:   f.Name,
				Summary: fmt.Sprintf("field %q is %d characters long; the limit is %d", f.Name, utf8.RuneCountInString(s), f.MaxLen),
				Hint:    "shorten it",
			})
		}
		if f.Required && strings.TrimSpace(s) == "" {
			return diag.New(diag.Diagnostic{
				Code:    diag.CodeEmptyField,
				File:    file,
				Field:   f.Name,
				Summary: fmt.Sprintf("required field %q must not be empty", f.Name),
				Hint:    "give it a value",
			})
		}
	}
	return nil
}
