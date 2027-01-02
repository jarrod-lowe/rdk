package parse

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// validateFields checks a decoded definition's fields against its kind's
// schema and returns the attrs a kind receives: strings and booleans as-is,
// integers as int and type references as schema.TypeRef. It is separate from parseFile so
// the field rules can be tested against a schema literal, without the kind
// registry.
func validateFields(file, kindName string, k schema.Kind, doc map[string]any, also ...string) (map[string]any, error) {
	// First, so a field that moved is told where it went and every one is
	// reported together, instead of the first being rejected as unknown.
	if k.Moved != nil {
		if errs := k.Moved(doc); len(errs) > 0 {
			var out []error
			for _, fe := range errs {
				if !diag.Known(fe.Code) {
					return nil, diag.New(diag.Diagnostic{
						Code:    diag.CodeInternal,
						File:    file,
						Field:   fe.Field,
						Summary: fmt.Sprintf("kind %q reported unregistered error code %q for a moved field: %s", kindName, fe.Code, fe.Summary),
						Hint:    "this is an rdk bug: report it",
					})
				}
				out = append(out, diag.New(diag.Diagnostic{Code: fe.Code, File: file, Field: fe.Field, Summary: fe.Summary, Hint: fe.Hint}))
			}
			if len(out) == 1 {
				return nil, out[0]
			}
			return nil, errors.Join(out...)
		}
	}
	attrs, err := checkFields(file, "", fmt.Sprintf("kind %q", kindName), k.Fields, doc, also...)
	if err != nil {
		return nil, err
	}
	for _, f := range k.Fields {
		_, given := attrs[f.Name]
		_, has := attrs[f.Needs]
		if given && f.Needs != "" && !has {
			return nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeFieldNeedsAnother,
				File:    file,
				Field:   f.Name,
				Summary: fmt.Sprintf("field %q does nothing without the field %q", f.Name, f.Needs),
				Hint:    fmt.Sprintf("add %q, or remove %q", f.Needs, f.Name),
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

// ValidateSettings checks a settings mapping (one connection entry) against an
// offer's fields with exactly the rules kind fields get, and returns it
// normalised with defaults applied. Diagnostics name each field under prefix,
// for example "connections.photos[0]" gives "connections.photos[0].profile"; an
// empty prefix names bare fields. The input is not modified. The returned error
// is a *diag.Error.
func ValidateSettings(file, prefix string, fields []schema.Field, doc map[string]any) (map[string]any, error) {
	return checkFields(file, prefix, "this connection", fields, doc)
}

// ValidateDocument checks a decoded document that is not a definition (a
// deployment file) against fields, with exactly the rules kind fields get, and
// returns it normalised with defaults applied. subject names what owns the
// fields in messages ("a deployment file"). The input is not modified. The
// returned error is a *diag.Error.
func ValidateDocument(file, subject string, fields []schema.Field, doc map[string]any) (map[string]any, error) {
	return checkFields(file, "", subject, fields, doc)
}

// checkFields is the per-field validation shared by definitions and
// connection settings. subject names what owns the fields in messages; also
// names valid fields that the caller has taken out of doc and checks itself.
// Defaults are applied before the required check, so a field with a Default is
// never missing, and the default goes through the same validation.
func checkFields(file, prefix, subject string, fields []schema.Field, doc map[string]any, also ...string) (map[string]any, error) {
	qualify := func(name string) string {
		if prefix == "" {
			return name
		}
		return prefix + "." + name
	}
	byName := make(map[string]schema.Field, len(fields))
	names := make([]string, 0, len(fields)) // declaration order, as the kind lists them
	var valid []string                      // the same, with what each may be if it is one of a few
	for _, f := range fields {
		byName[f.Name] = f
		if !f.Planned {
			names = append(names, f.Name)
			if f.Type == schema.StringType && len(f.Choices) > 0 {
				valid = append(valid, fmt.Sprintf("%s (%s)", f.Name, strings.Join(f.Choices, ", ")))
			} else {
				valid = append(valid, f.Name)
			}
		}
	}
	names = append(names, also...)
	valid = append(valid, also...)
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
		if byName[key].Planned {
			return nil, notSupportedYet(file, qualify(key), fmt.Sprintf("field %q", qualify(key)))
		}
		if _, ok := byName[key]; !ok {
			return nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeUnknownField,
				File:    file,
				Field:   qualify(key),
				Summary: fmt.Sprintf("unknown field %q for %s%s", qualify(key), subject, didYouMean(key, names)),
				Hint:    "valid fields: " + strings.Join(valid, ", "),
			})
		}
		attrs[key] = doc[key]
	}
	for _, f := range fields {
		if f.Planned {
			continue // absent, or refused above
		}
		if _, present := attrs[f.Name]; !present && f.Default != nil {
			attrs[f.Name] = f.Default
		}
		// An absent object is present with its nested defaults applied, so a
		// kind reads state.prefix without caring whether the author wrote the
		// block. Not when a nested field is required: there is nothing valid
		// to invent, and an absent optional object is simply absent.
		if _, present := attrs[f.Name]; !present && f.Type == schema.ObjectType && !hasRequired(f.Fields) {
			attrs[f.Name] = map[string]any{}
		}
		// The qualified name is what diagnostics and the per-type checks
		// print; f is a copy, so the schema is untouched.
		orig := f.Name
		f.Name = qualify(orig)
		if f.Required {
			if _, present := attrs[orig]; !present {
				return nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeMissingField,
					File:    file,
					Field:   f.Name,
					Summary: fmt.Sprintf("%s has required field %q — %s", subject, f.Name, f.Description),
					Hint:    "example: " + f.Example,
				})
			}
		}

		v, present := attrs[orig]
		if !present {
			continue
		}
		// An explicit case per type, with a default that fails, so a FieldType
		// added later cannot pass through unvalidated.
		switch f.Type {
		case schema.IntType:
			n, err := parseIntOrWord(file, f, v)
			if err != nil {
				return nil, err
			}
			attrs[orig] = n
		case schema.BoolType:
			if byType, ok := v.(map[string]any); ok && f.ByType {
				values, err := checkByType(file, f, byType)
				if err != nil {
					return nil, err
				}
				attrs[orig] = values
				continue
			}
			if err := checkBool(file, f, orig, v); err != nil {
				return nil, err
			}
		case schema.ScalarType:
			if byType, ok := v.(map[string]any); ok && f.ByType {
				values, err := checkByType(file, f, byType)
				if err != nil {
					return nil, err
				}
				attrs[orig] = values
				continue
			}
			s, err := parseScalar(file, f, v)
			if err != nil {
				return nil, err
			}
			attrs[orig] = s
		case schema.TypeRefType:
			ref, err := parseTypeRef(file, f, v)
			if err != nil {
				return nil, err
			}
			attrs[orig] = ref
		case schema.StringType, schema.IdentifierType:
			if byType, ok := v.(map[string]any); ok && f.ByType {
				values, err := checkByType(file, f, byType)
				if err != nil {
					return nil, err
				}
				attrs[orig] = values
				continue
			}
			if err := checkString(file, f, v); err != nil {
				return nil, err
			}
		case schema.ObjectType:
			nested, err := checkObject(file, f, v)
			if err != nil {
				return nil, err
			}
			attrs[orig] = nested
		case schema.ListType:
			byType, isMap := v.(map[string]any)
			if f.ByType && isMap {
				lists, err := listByType(file, f, byType)
				if err != nil {
					return nil, err
				}
				attrs[orig] = lists
				break
			}
			items, err := checkList(file, f, v)
			if err != nil {
				return nil, err
			}
			attrs[orig] = items
		case schema.MapType:
			entries, err := checkMap(file, f, v)
			if err != nil {
				return nil, err
			}
			attrs[orig] = entries
		case schema.FreeType:
			if m, ok := v.(map[string]any); !ok || len(m) == 0 {
				return nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeFieldNotObject,
					File:    file,
					Field:   f.Name,
					Summary: fmt.Sprintf("field %q must be a mapping with something in it, got %s", f.Name, showValue(v)),
					Hint:    "example: " + f.Example,
				})
			}
		case schema.StatementsType, schema.AccessType:
			// parseFile has replaced it: the text it needs is not in doc.
			if _, ok := v.([]perm.Statement); !ok {
				return nil, diag.New(diag.Diagnostic{
					Code:    diag.CodeInternal,
					File:    file,
					Field:   f.Name,
					Summary: fmt.Sprintf("field %q holds statements where rdk does not read them", f.Name),
					Hint:    "this is an rdk bug: report it",
				})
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
	return attrs, nil
}

// notSupportedYet is the error for what is designed and not built.
func notSupportedYet(file, field, what string) error {
	return diag.New(diag.Diagnostic{
		Code:    diag.CodeNotSupportedYet,
		File:    file,
		Field:   field,
		Summary: what + " is not supported yet",
		Hint:    "remove it; it is planned for a later version of rdk",
	})
}

// hasRequired reports whether any of fields must be given.
func hasRequired(fields []schema.Field) bool {
	for _, f := range fields {
		if f.Required {
			return true
		}
	}
	return false
}

// checkList validates a ListType value: a sequence whose every item follows
// the field's Item rules. Items are named by position (reviewers[1]) so the
// diagnostic points at the one to fix. What it returns is as schema.ListType says; a kind
// that declares another sort of item (or no Item) has made a mistake the author cannot fix,
// reported as internal.
func checkList(file string, f schema.Field, v any) (any, error) {
	if s, isStr := v.(string); isStr && slices.Contains(f.Words, s) {
		return s, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotList,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be a list%s, got %s", f.Name, orWords(f), yamlType(v)),
			Hint:    "example: " + f.Example,
		})
	}
	if f.NotEmpty && len(list) == 0 {
		return nil, diag.New(diag.Diagnostic{
			Code:    diag.CodeEmptyField,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q is an empty list", f.Name),
			Hint:    "leave it out, or add an item; example: " + f.Example,
		})
	}
	if f.MaxItems > 0 && len(list) > f.MaxItems {
		return nil, diag.New(diag.Diagnostic{
			Code:    diag.CodeListTooLong,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q has %d items; the limit is %d", f.Name, len(list), f.MaxItems),
			Hint:    "shorten it",
		})
	}
	var typ schema.FieldType
	if f.Item != nil {
		typ = f.Item.Type
	}
	switch typ {
	case schema.StringType, schema.IdentifierType:
		out, err := checkItems(f, list, func(it schema.Field, v any) (string, error) {
			if err := checkString(file, it, v); err != nil {
				return "", err
			}
			return v.(string), nil
		})
		if err != nil {
			return nil, err
		}
		if err := checkRepeats(file, f, out); err != nil {
			return nil, err
		}
		return out, nil
	case schema.IntType:
		if len(f.Item.Words) > 0 {
			out, err := checkItems(f, list, func(it schema.Field, v any) (any, error) { return parseIntOrWord(file, it, v) })
			if err != nil {
				return nil, err
			}
			return out, nil
		}
		out, err := checkItems(f, list, func(it schema.Field, v any) (int, error) { return parseInt(file, it, v) })
		if err != nil {
			return nil, err
		}
		return out, nil
	case schema.ObjectType:
		out, err := checkItems(f, list, func(it schema.Field, v any) (map[string]any, error) { return checkObject(file, it, v) })
		if err != nil {
			return nil, err
		}
		return out, nil
	}
	return nil, diag.New(diag.Diagnostic{
		Code:    diag.CodeInternal,
		File:    file,
		Field:   f.Name,
		Summary: fmt.Sprintf("list field %q has no usable item description", f.Name),
		Hint:    "this is an rdk bug: report it",
	})
}

// checkItems is each item of a list, as check returns it, with the item's rules under its own name.
func checkItems[T any](f schema.Field, list []any, check func(schema.Field, any) (T, error)) ([]T, error) {
	out := make([]T, 0, len(list))
	for i, item := range list {
		it := *f.Item
		it.Name = fmt.Sprintf("%s[%d]", f.Name, i)
		if it.Example == "" {
			it.Example = f.Example
		}
		v, err := check(it, item)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// checkObject validates a mapping of named settings.
func checkObject(file string, f schema.Field, v any) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotObject,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be a mapping, got %s", f.Name, yamlType(v)),
			Hint:    "example: " + f.Example,
		})
	}
	return checkFields(file, f.Name, fmt.Sprintf("field %q", f.Name), f.Fields, m)
}

// checkRepeats refuses an item that is in a list twice, if the field says so.
func checkRepeats(file string, f schema.Field, items []string) error {
	if !f.Unique {
		return nil
	}
	seen := map[string]int{}
	for i, s := range items {
		key := s
		if f.UniqueFold {
			key = strings.ToLower(s)
		}
		if first, dup := seen[key]; dup {
			name := fmt.Sprintf("%s[%d]", f.Name, i)
			return diag.New(diag.Diagnostic{
				Code:    diag.CodeListDuplicate,
				File:    file,
				Field:   name,
				Summary: fmt.Sprintf("field %q repeats %q, already given as %s[%d]", name, s, f.Name, first),
				Hint:    "remove the repeat",
			})
		}
		seen[key] = i
	}
	return nil
}

// checkMapKey applies the field's rule for its keys: KeyPattern if it has one,
// else the resource-name rule. name is the entry's dotted path.
func checkMapKey(file string, f schema.Field, name, key string) error {
	if f.KeyPattern == "" {
		if identifierPattern.MatchString(key) {
			return nil
		}
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotIdentifier,
			File:    file,
			Field:   name,
			Summary: fmt.Sprintf("the name %q in field %q must be a resource name", key, f.Name),
			Hint:    "use lowercase letters, digits and dashes, starting with a letter and not ending with a dash; e.g. " + nameExample(key, 0),
		})
	}
	re, err := regexp.Compile(f.KeyPattern)
	if err != nil {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeInternal,
			File:    file,
			Field:   name,
			Summary: fmt.Sprintf("field %q has a key pattern that does not compile: %v", f.Name, err),
			Hint:    "this is an rdk bug: report it",
		})
	}
	if !re.MatchString(key) {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldBadFormat,
			File:    file,
			Field:   name,
			Summary: fmt.Sprintf("the name %q in field %q must be %s", key, f.Name, f.KeyPatternHint),
			Hint:    "example: " + f.Example,
		})
	}
	return nil
}

// checkMap validates a MapType value: a mapping whose keys follow the
// resource-name rule (or the field's KeyPattern) and whose every value follows the field's Item rules (a
// string, a whole number, a scalar, a list, or an object checked field by field). Entries are named by their
// dotted path (environments.dev.region). Keys are visited in sorted order, so
// identical input always reports the same first problem. A map that declares
// no usable Item is the kind's mistake, reported as internal.
func checkMap(file string, f schema.Field, v any) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotObject,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be a mapping, got %s", f.Name, yamlType(v)),
			Hint:    "example: " + f.Example,
		})
	}
	if f.Item == nil || (f.Item.Type != schema.StringType && f.Item.Type != schema.IdentifierType && f.Item.Type != schema.IntType && f.Item.Type != schema.BoolType && f.Item.Type != schema.ScalarType && f.Item.Type != schema.ListType && f.Item.Type != schema.ObjectType) || (f.ByType && f.Item.Type != schema.ScalarType && f.Item.Type != schema.ListType) {
		return nil, diag.New(diag.Diagnostic{
			Code:    diag.CodeInternal,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("map field %q has no usable item description", f.Name),
			Hint:    "this is an rdk bug: report it",
		})
	}
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]any, len(m))
	for _, key := range keys {
		it := *f.Item
		it.Name = f.Name + "." + key
		if it.Example == "" {
			it.Example = f.Example
		}
		if err := checkMapKey(file, f, it.Name, key); err != nil {
			return nil, err
		}
		if byType, ok := m[key].(map[string]any); ok && f.ByType {
			check := checkByType
			if it.Type == schema.ListType {
				check = listByType
			}
			values, err := check(file, it, byType)
			if err != nil {
				return nil, err
			}
			out[key] = values
			continue
		}
		if it.Type == schema.ObjectType {
			nested, err := checkObject(file, it, m[key])
			if err != nil {
				return nil, err
			}
			out[key] = nested
			continue
		}
		if it.Type == schema.ListType {
			items, err := checkList(file, it, m[key])
			if err != nil {
				return nil, err
			}
			out[key] = items
			continue
		}
		if it.Type == schema.IntType {
			n, err := parseIntOrWord(file, it, m[key])
			if err != nil {
				return nil, err
			}
			out[key] = n
			continue
		}
		if it.Type == schema.BoolType {
			if err := checkBool(file, it, key, m[key]); err != nil {
				return nil, err
			}
			out[key] = m[key]
			continue
		}
		if it.Type == schema.ScalarType {
			s, err := parseScalar(file, it, m[key])
			if err != nil {
				return nil, err
			}
			out[key] = s
			continue
		}
		if err := checkString(file, it, m[key]); err != nil {
			return nil, err
		}
		out[key] = m[key]
	}
	return out, nil
}

// checkByType validates an item that is given by type of environment: each value follows
// the item's rules. The keys are left to internal/settings, which can say what type an
// environment has if its name is given in place of it.
func checkByType(file string, item schema.Field, byType map[string]any) (schema.ByType, error) {
	out := make(schema.ByType, len(byType))
	for _, typ := range slices.Sorted(maps.Keys(byType)) {
		it := item
		it.Name = item.Name + "." + typ
		v := byType[typ]
		var err error
		switch it.Type {
		case schema.ScalarType:
			v, err = parseScalar(file, it, v)
		case schema.BoolType:
			err = checkBool(file, it, typ, v)
		default:
			err = checkString(file, it, v)
		}
		if err != nil {
			return nil, err
		}
		out[typ] = v
	}
	return out, nil
}

// listByType checks each list of a field that is given by type of environment
// (schema.Field.ByType), under the field's own rules. As for an item, internal/settings
// checks the keys.
func listByType(file string, f schema.Field, byType map[string]any) (schema.ByType, error) {
	out := make(schema.ByType, len(byType))
	for _, typ := range slices.Sorted(maps.Keys(byType)) {
		of := f
		of.Name = f.Name + "." + typ
		items, err := checkList(file, of, byType[typ])
		if err != nil {
			return nil, err
		}
		out[typ] = items
	}
	return out, nil
}

// checkString applies the string and identifier rules to a StringType or
// IdentifierType value.
func checkString(file string, f schema.Field, v any) error {
	s, isStr := v.(string)
	if !isStr && f.RejectNumber && f.Type == schema.StringType && isNumber(v) {
		// The author meant a string of digits. For a whole number the hint
		// quotes the value as rdk received it. YAML may already have changed
		// what was typed (leading zeros are dropped, and a number written
		// with a leading zero and only octal digits, or in hex, is read as such), so
		// the hint says to re-type it; other numbers (a fraction, hex, .inf)
		// keep nothing of the author's text, so the hint can only give the
		// example.
		var how string
		switch n := v.(type) {
		case int, int64, uint64:
			how = fmt.Sprintf("write it in quotes, as %s: \"%d\"", f.Name, n)
		default:
			how = fmt.Sprintf("write it in quotes, e.g. %s: %s", f.Name, f.Example)
		}
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeNumberNotString,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q is written as a number, but must be a string of digits", f.Name),
			Hint:    how + "; YAML reads an unquoted number as a number and drops leading zeros, so the value may already differ from what was typed: type it again exactly",
		})
	}
	if !isStr {
		hint := "example: " + f.Example
		if address, ok := splitAddress(v); ok {
			hint = fmt.Sprintf("write it in quotes, as %q: in a list inside { }, the : before the port is read as that of a mapping", address)
		}
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotString,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be a string, got %s", f.Name, yamlType(v)),
			Hint:    hint,
		})
	}
	if slices.Contains(f.PlannedChoices, s) {
		return notSupportedYet(file, f.Name, fmt.Sprintf("the value %q of field %q", s, f.Name))
	}
	if (f.Type == schema.StringType || f.Type == schema.IdentifierType) && len(f.Choices) > 0 && !slices.Contains(f.Choices, s) {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldNotInChoices,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be one of %s, got %q%s", f.Name, strings.Join(f.Choices, ", "), s, didYouMean(s, f.Choices)),
			// No example: it is only one of the choices, and may be a wrong one to copy,
			// as stage is for an environment whose type should be prod.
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
				Summary: fmt.Sprintf("field %q must be a resource name: %q", f.Name, s),
				Hint:    "use lowercase letters, digits and dashes, starting with a letter and not ending with a dash; e.g. " + nameExample(s, f.MaxLen),
			})
		}
		if err := checkLength(file, f, s); err != nil {
			return err
		}
	case schema.StringType:
		// DD-12: a definition names values and never computes them.
		// Terraform reads "${" and "%{" in any JSON string argument
		// as template syntax, and JSON encoding does not escape
		// them, so a value carrying either would be evaluated, not
		// kept as text. Terraform's own "$${" escape is rejected too:
		// accepting it would make authors learn the target's quoting.
		rest := s
		for _, name := range f.Placeholders {
			rest = strings.ReplaceAll(rest, "${"+name+"}", "")
		}
		if len(f.Placeholders) > 0 && strings.Contains(rest, "${") {
			return diag.New(diag.Diagnostic{
				Code:    diag.CodeTemplateSyntax,
				File:    file,
				Field:   f.Name,
				Summary: fmt.Sprintf("field %q has a placeholder that rdk does not fill in there: %q", f.Name, s),
				Hint:    "it can have ${" + strings.Join(f.Placeholders, "}, ${") + "}",
			})
		}
		if strings.Contains(rest, "${") || strings.Contains(rest, "%{") {
			return diag.New(diag.Diagnostic{
				Code:    diag.CodeTemplateSyntax,
				File:    file,
				Field:   f.Name,
				Summary: fmt.Sprintf("field %q contains Terraform template syntax (\"${\" or \"%%{\"), which would be evaluated rather than kept as text: %q", f.Name, s),
				Hint:    "reword it without \"${\" or \"%{\"; definitions hold plain values, never expressions",
			})
		}
		if err := checkLength(file, f, s); err != nil {
			return err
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
		// After the empty check, so a blank value is reported as blank (as
		// for every other string field), not as a format problem.
		if err := checkPattern(file, f, s); err != nil {
			return err
		}
	}
	return nil
}

// splitAddress is the address of a web page that the YAML library split at its port, as it does
// in { prod: [http://localhost:5173] } and not outside the braces: a mapping of http://localhost
// to 5173.
func splitAddress(v any) (string, bool) {
	m, _ := v.(map[string]any)
	if len(m) != 1 {
		return "", false
	}
	for host, port := range m {
		if isNumber(port) && (strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://")) {
			return fmt.Sprintf("%s:%v", host, port), true
		}
	}
	return "", false
}

func isNumber(v any) bool {
	switch v.(type) {
	case int, int64, uint64, float64:
		return true
	}
	return false
}

// checkPattern applies Field.Pattern. A pattern that does not compile is a
// kind's bug, not the author's, so it is reported as internal.
func checkPattern(file string, f schema.Field, s string) error {
	if f.Pattern == "" {
		return nil
	}
	re, err := regexp.Compile(f.Pattern)
	if err != nil {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeInternal,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q has a pattern that does not compile: %v", f.Name, err),
			Hint:    "this is an rdk bug: report it",
		})
	}
	if !re.MatchString(s) {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeFieldBadFormat,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q must be %s, got %q", f.Name, f.PatternHint, s),
			Hint:    "example: " + f.Example,
		})
	}
	return nil
}

// checkLength applies Field.MaxLen, in characters, to a StringType or
// IdentifierType value.
func checkLength(file string, f schema.Field, s string) error {
	if f.MaxLen > 0 && utf8.RuneCountInString(s) > f.MaxLen {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeStringTooLong,
			File:    file,
			Field:   f.Name,
			Summary: fmt.Sprintf("field %q is %d characters long; the limit is %d", f.Name, utf8.RuneCountInString(s), f.MaxLen),
			Hint:    "shorten it",
		})
	}
	return nil
}

// nameExample is the example a bad name's hint gives: the rejected text made
// into a valid name when that differs from it, else a stock one.
func nameExample(bad string, maxLen int) string {
	if slug := schema.ResourceSlug(bad, maxLen); slug != bad {
		return slug
	}
	return "photo-store"
}
