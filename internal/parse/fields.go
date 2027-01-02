package parse

import (
	"errors"
	"fmt"
	"go/token"
	"math"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// showValue renders a value for a diagnostic the way the other parse errors
// do: its YAML type, plus the value where that helps and is short. Strings are
// quoted so "256" is distinguishable from 256; null has no value to show;
// mappings and lists show only their type, since printing them could be long
// and Go's rendering of them is not YAML.
func showValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return fmt.Sprintf("string %q", x)
	case map[string]any, map[any]any, []any:
		return yamlType(v)
	}
	return fmt.Sprintf("%s %v", yamlType(v), v)
}

// checkBool validates a BoolType value. The key is what stands before it in the file.
func checkBool(file string, f schema.Field, key string, v any) error {
	if _, ok := v.(bool); ok {
		return nil
	}
	return diag.New(diag.Diagnostic{
		Code:    diag.CodeFieldNotBool,
		File:    file,
		Field:   f.Name,
		Summary: fmt.Sprintf("field %q must be true or false, got %s", f.Name, showValue(v)),
		Hint:    fmt.Sprintf("write %[1]s: true or %[1]s: false, without quotes", key),
	})
}

// parseIntOrWord is parseInt, and takes the field's words too, as they are.
func parseIntOrWord(file string, f schema.Field, v any) (any, error) {
	if s, ok := v.(string); ok && slices.Contains(f.Words, s) {
		return s, nil
	}
	return parseInt(file, f, v)
}

// orWords is the field's words, for the end of a message that says what it takes.
func orWords(f schema.Field) string {
	if len(f.Words) == 0 {
		return ""
	}
	return " or " + strings.Join(f.Words, " or ")
}

// parseInt validates an IntType value and normalises it to Go's int. goccy
// decodes a YAML integer into map[string]any as uint64 when it is
// non-negative and int64 when negative, and a value written with a fraction
// (256.0) as float64; kinds should not have to know that, so every accepted
// form leaves here as int. goccy also hands back a string for numbers it does
// not read as numbers (1e3, integers beyond uint64), which is handled below.
func parseInt(file string, f schema.Field, v any) (int, error) {
	notInt := func(hint string) error {
		if hint == "" {
			hint = "example: " + f.Example
		}
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotInt,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be a whole number%s, got %s", f.Name, orWords(f), showValue(v)),
			Hint:    hint,
		})
	}
	outOfRange := func(negative bool) error {
		var summary string
		if f.Min == nil && f.Max == nil {
			size := "large"
			if negative {
				size = "small"
			}
			summary = fmt.Sprintf("field %q is %v, too %s for a whole number", f.Name, v, size)
		} else {
			summary = fmt.Sprintf("field %q is %v, outside the allowed range %s%s", f.Name, v, boundsText(f), orWords(f))
		}
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeIntOutOfRange,
			File:    file,
			Field:   f.Name,
			Summary: summary,
			Hint:    "example: " + f.Example,
		})
	}

	var n int64
	switch x := v.(type) {
	case uint64:
		if x > math.MaxInt64 {
			return 0, outOfRange(false)
		}
		n = int64(x)
	case int64:
		n = x
	case int:
		n = int64(x)
	case float64:
		if x != math.Trunc(x) || math.IsInf(x, 0) || math.IsNaN(x) {
			return 0, notInt("")
		}
		// 2^63 is exactly representable; anything at or beyond it overflows int64.
		if x >= math.Exp2(63) || x < -math.Exp2(63) {
			return 0, outOfRange(x < 0)
		}
		n = int64(x)
	case string:
		// A string that reads as a number was written as one in a form goccy
		// does not decode. Say so rather than the unhelpful "got string".
		const plain = "this reads as a number written in a form rdk does not accept; use plain digits, without quotes or an exponent"
		if bi, ok := new(big.Int).SetString(strings.TrimPrefix(x, "+"), 10); ok {
			if !bi.IsInt64() {
				return 0, outOfRange(bi.Sign() < 0)
			}
			return 0, notInt(plain)
		}
		if fl, err := strconv.ParseFloat(x, 64); (err == nil || errors.Is(err, strconv.ErrRange)) && strings.ContainsAny(x, "0123456789") {
			if math.IsInf(fl, 0) || fl >= math.Exp2(63) || fl < -math.Exp2(63) {
				return 0, outOfRange(fl < 0)
			}
			return 0, notInt(plain)
		}
		return 0, notInt("")
	default:
		return 0, notInt("")
	}
	if (f.Min != nil && n < int64(*f.Min)) || (f.Max != nil && n > int64(*f.Max)) {
		return 0, outOfRange(n < 0)
	}
	if len(f.IntChoices) > 0 && !slices.Contains(f.IntChoices, int(n)) {
		return 0, diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotInChoices,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be one of %s, got %d", f.Name, strings.Trim(strings.ReplaceAll(fmt.Sprint(f.IntChoices), " ", ", "), "[]"), n),
		})
	}
	// int is 64-bit on every platform rdk ships for; refuse rather than wrap
	// if that ever stops being true.
	if int64(int(n)) != n {
		return 0, outOfRange(n < 0)
	}
	return int(n), nil
}

// parseScalar validates a ScalarType value and normalises it to a string, an
// int or a bool. A string gets the rules every string field gets, so Terraform
// template syntax is refused.
func parseScalar(file string, f schema.Field, v any) (any, error) {
	switch v.(type) {
	case bool:
		return v, nil
	case string:
		f.Type = schema.StringType
		if err := checkString(file, f, v); err != nil {
			return nil, err
		}
		return v, nil
	case int, int64, uint64:
		n, err := parseInt(file, f, v)
		if err != nil {
			return nil, err
		}
		return n, nil
	}
	hint := "example: " + f.Example
	if _, fraction := v.(float64); fraction {
		hint = "write a number with a fraction in quotes; if it is for a module's variable, give that the type number, and Terraform converts it"
	}
	return nil, diag.New(diag.Diagnostic{
		Code:    diag.CodeFieldNotScalar,
		File:    file,
		Field:   f.Name,
		Summary: fmt.Sprintf("field %q must be a string, a whole number, or true or false, got %s", f.Name, showValue(v)),
		Hint:    hint,
	})
}

func boundsText(f schema.Field) string {
	switch {
	case f.Min != nil && f.Max != nil:
		return fmt.Sprintf("%d to %d", *f.Min, *f.Max)
	case f.Min != nil:
		return fmt.Sprintf("at least %d", *f.Min)
	default:
		return fmt.Sprintf("at most %d", *f.Max)
	}
}

// parseTypeRef validates a TypeRefType value: a mapping with exactly one of
// `aws` (a name from the field's Choices), `type` (an exported Go
// identifier of the user's) or `schema` (the name of one of the project's schemas, if the field takes one). The AWS names come from the field so parse stays
// kind-agnostic.
func parseTypeRef(file string, f schema.Field, v any) (schema.TypeRef, error) {
	forms := "write { aws: <Name> } for an AWS type or { type: <ExportedName> } for your own"
	if len(f.Choices) == 0 {
		forms = "write { type: <ExportedName> }, for a type of your own"
	}
	which := "aws or type"
	if f.OrSchema {
		which = "aws, type or schema"
		forms += ", or { schema: <name> } for a schema in " + schema.SchemasDir + "/"
	}
	bad := func(format string, args ...any) error {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeBadTypeRef,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q "+format, append([]any{f.Name}, args...)...),
			Hint:    forms + "; example: " + f.Example,
		})
	}
	m, ok := v.(map[string]any)
	if !ok {
		return schema.TypeRef{}, bad("must be a mapping with one key, %s, got %s", which, showValue(v))
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) != 1 {
		return schema.TypeRef{}, bad("must have exactly one key, %s, got %d: %s", which, len(keys), strings.Join(keys, ", "))
	}
	key := keys[0]
	if key == "schema" && !f.OrSchema {
		return schema.TypeRef{}, bad("takes no schema; name it in " + schema.SchemasField + ", in place of this field")
	}
	if key != "aws" && key != "type" && key != "schema" {
		return schema.TypeRef{}, bad("has unknown key %q; the only keys are %s", key, strings.Replace(which, " or ", " and ", 1))
	}
	s, isStr := m[key].(string)
	if !isStr {
		return schema.TypeRef{}, bad("%s must be a string, got %s", key, showValue(m[key]))
	}
	if key == "aws" && len(f.Choices) == 0 {
		return schema.TypeRef{}, bad("takes only a type of your own, and not AWS's %q", s)
	}
	if key == "schema" {
		if !schema.IsSchemaName(s) {
			return schema.TypeRef{}, bad("schema %q cannot be the name of one: it is that of a file in "+schema.SchemasDir+"/, without .yaml, with the name of its external-schemas and a / before it if it is of another repository", s)
		}
		return schema.TypeRef{Schema: s}, nil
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
