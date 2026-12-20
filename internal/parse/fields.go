package parse

import (
	"fmt"
	"go/token"
	"math"
	"sort"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// parseInt validates an IntType value and normalises it to Go's int. goccy
// decodes a YAML integer into map[string]any as uint64 when it is
// non-negative and int64 when negative, and a value written with a fraction
// (256.0) as float64; kinds should not have to know that, so every accepted
// form leaves here as int.
func parseInt(file string, f schema.Field, v any) (int, error) {
	notInt := func() error {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotInt,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be a whole number, got %s %v", f.Name, yamlType(v), v),
			Hint:    "example: " + f.Example,
		})
	}
	outOfRange := func() error {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeIntOutOfRange,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q is %v, outside the allowed range %s", f.Name, v, boundsText(f)),
			Hint:    "example: " + f.Example,
		})
	}

	var n int64
	switch x := v.(type) {
	case uint64:
		if x > math.MaxInt64 {
			return 0, outOfRange()
		}
		n = int64(x)
	case int64:
		n = x
	case int:
		n = int64(x)
	case float64:
		if x != math.Trunc(x) || math.IsInf(x, 0) || math.IsNaN(x) {
			return 0, notInt()
		}
		// 2^63 is exactly representable; anything at or beyond it overflows int64.
		if x >= math.Exp2(63) || x < -math.Exp2(63) {
			return 0, outOfRange()
		}
		n = int64(x)
	default:
		return 0, notInt()
	}
	if (f.Min != nil && n < int64(*f.Min)) || (f.Max != nil && n > int64(*f.Max)) {
		return 0, outOfRange()
	}
	// int is 64-bit on every platform rdk ships for; refuse rather than wrap
	// if that ever stops being true.
	if int64(int(n)) != n {
		return 0, outOfRange()
	}
	return int(n), nil
}

func boundsText(f schema.Field) string {
	switch {
	case f.Min != nil && f.Max != nil:
		return fmt.Sprintf("%d to %d", *f.Min, *f.Max)
	case f.Min != nil:
		return fmt.Sprintf("at least %d", *f.Min)
	case f.Max != nil:
		return fmt.Sprintf("at most %d", *f.Max)
	}
	return "any whole number"
}

// parseTypeRef validates a TypeRefType value: a mapping with exactly one of
// `aws` (a name from the field's Choices) or `type` (an exported Go
// identifier of the user's). The AWS names come from the field so parse stays
// kind-agnostic.
func parseTypeRef(file string, f schema.Field, v any) (schema.TypeRef, error) {
	bad := func(format string, args ...any) error {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeBadTypeRef,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q "+format, append([]any{f.Name}, args...)...),
			Hint:    "write { aws: <Name> } for an AWS type or { type: <ExportedName> } for your own; example: " + f.Example,
		})
	}
	m, ok := v.(map[string]any)
	if !ok {
		return schema.TypeRef{}, bad("must be a mapping with one key, aws or type, got %s %v", yamlType(v), v)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) != 1 {
		return schema.TypeRef{}, bad("must have exactly one key, aws or type, got %d: %s", len(keys), strings.Join(keys, ", "))
	}
	key := keys[0]
	if key != "aws" && key != "type" {
		return schema.TypeRef{}, bad("has unknown key %q; the only keys are aws and type", key)
	}
	s, isStr := m[key].(string)
	if !isStr {
		return schema.TypeRef{}, bad("%s must be a string, got %s %v", key, yamlType(m[key]), m[key])
	}
	if key == "type" {
		// go/token is the compiler's own definition, so a name accepted here
		// is one the generated code can actually declare and export.
		if !token.IsIdentifier(s) || token.IsKeyword(s) || !token.IsExported(s) {
			return schema.TypeRef{}, bad("type %q must be an exported Go identifier (start with a capital letter; not a keyword)", s)
		}
		return schema.TypeRef{Type: s}, nil
	}
	for _, c := range f.Choices {
		if c == s {
			return schema.TypeRef{AWS: s}, nil
		}
	}
	return schema.TypeRef{}, diag.New(diag.Diagnostic{
		Code:    diag.CodeUnknownAWSType,
		File:    file,
		Field:   f.Name,
		Summary: fmt.Sprintf("unknown AWS type %q for field %q%s", s, f.Name, didYouMean(s, f.Choices)),
		Hint:    "known AWS types: " + strings.Join(f.Choices, ", ") + "; or use type: for your own",
	})
}
