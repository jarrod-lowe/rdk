package typescript

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	maxAddress = 1024
	maxAllowed = 50
)

// plainAddress is an address that every program reads in the same way. The pipeline holds the
// settings themselves to the same rule: plain, in settings-lib.sh. A test compares the two.
var plainAddress = regexp.MustCompile(`^(https|wss)://[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:[1-9][0-9]{0,4})?(/[A-Za-z0-9._~@+=-]+)*/?$`)

// dots is a part of a path that leads somewhere else.
var dots = regexp.MustCompile(`/\.\.?(/|$)`)

// wrongAddress is what is wrong with an address, or "". It is not repeated in any message, as it can
// have a password in it.
func wrongAddress(address string, schemes ...string) string {
	scheme, rest, _ := strings.Cut(address, "://")
	host, _, _ := strings.Cut(rest, "/")
	switch {
	case !slices.Contains(schemes, scheme):
		return "does not begin with " + strings.Join(schemes, ":// or ") + "://"
	case strings.Contains(host, "@"):
		return "has a user name in it"
	case strings.Contains(address, "*"):
		return "has a *, and only whole addresses are compared"
	case strings.ContainsAny(address, "?#"):
		return "has a ? or a # in it"
	case dots.MatchString(address):
		return "has a . or .. as a part of its path"
	case !plainAddress.MatchString(address):
		return "is not a plain address: a host in small letters, a port and a path if there is one, and in the path only letters, digits and . _ ~ @ + = -"
	}
	return ""
}

// validate is the kind's schema.Kind.Validate hook.
func validate(attrs map[string]any) *schema.FieldError {
	source, allowed := byType[string](attrs[SourceField]), byType[[]string](attrs[allowedField])
	if len(source) > 0 && len(allowed) == 0 {
		return &schema.FieldError{Code: diag.CodeMissingField, Field: allowedField,
			Summary: fmt.Sprintf("field %q is missing, and %q needs it: the settings say where the app sends what people type, so somebody has to say which addresses are right", allowedField, SourceField),
			Hint:    "list them, such as " + allowedField + ": [https://api.example.com]"}
	}
	name := func(field, typ string) string {
		if _, given := attrs[field].(schema.ByType); given {
			return schema.SettingName(field, typ)
		}
		return field
	}
	refuse := func(field, why, example string) *schema.FieldError {
		return &schema.FieldError{Code: diag.CodeAppAddress, Field: field, Summary: fmt.Sprintf("%q %s", field, why), Hint: "write an address such as " + example}
	}
	for _, typ := range slices.Sorted(maps.Keys(source)) {
		if why := wrongAddress(source[typ], "https"); why != "" {
			return refuse(name(SourceField, typ), why, "https://core.example.com/web-settings.json")
		}
	}
	for _, typ := range slices.Sorted(maps.Keys(allowed)) {
		for i, address := range allowed[typ] {
			if why := wrongAddress(address, "https", "wss"); why != "" {
				return refuse(fmt.Sprintf("%s[%d]", name(allowedField, typ), i), why, "https://api.example.com, or https://api.example.com/v1 for that path and what is below it")
			}
		}
	}
	return nil
}

// byType is a field that is one value or a value for each type of environment, always as the second.
// It is empty if the field is not there.
func byType[T any](v any) map[string]T {
	out := map[string]T{}
	given, ok := v.(schema.ByType)
	if !ok {
		given = schema.ByType{schema.DefaultType: v}
	}
	for typ, one := range given {
		if value, ok := one.(T); ok {
			out[typ] = value
		}
	}
	return out
}
