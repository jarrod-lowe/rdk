package policy

import (
	"fmt"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Whole is the settings of a kind of policy that is about the whole project, and not about one kind: those at its top,
// and the field that would name one of its places. It is false for every other kind.
func Whole(policyKind string) (fields []schema.Field, place schema.Field, ok bool) {
	switch policyKind {
	case Alarms:
		return []schema.Field{SendField()}, PlaceField(), true
	case Audit:
		return AuditFields(), AuditPlaceField(), true
	}
	return nil, schema.Field{}, false
}

// wholeSetting is a setting at the top of such a policy, with a value of it for a hint.
type wholeSetting struct{ name, example string }

// validateWhole refuses a policy that says nothing, or a part of it with no value, as either is more likely
// a mistake. example is a place.
func validateWhole(attrs map[string]any, place schema.Field, example string, top []wholeSetting) *schema.FieldError {
	says := false
	nothing := func(field string, values any, hint string) *schema.FieldError {
		if m, _ := values.(map[string]any); len(m) > 0 {
			says = true
			return nil
		}
		return &schema.FieldError{Code: diag.CodeMissingField, Field: field,
			Summary: fmt.Sprintf("%q has no value, so it says nothing", field), Hint: hint}
	}
	const byType = "add one for " + Default + " or for a type of environment, for example "
	var names []string
	for _, s := range top {
		names = append(names, "no "+s.name)
		if values, ok := attrs[s.name]; ok {
			if fe := nothing(s.name, values, byType+s.example); fe != nil {
				return fe
			}
		}
	}
	if values, ok := attrs[place.EntriesIn]; ok {
		if fe := nothing(place.EntriesIn, values, "add a place, for example "+place.Example+": "+example); fe != nil {
			return fe
		}
	}
	defaults, _ := attrs["defaults"].(map[string]any) // parse adds an empty one
	if values, ok := defaults[place.EntryBlock()]; ok {
		if fe := nothing("defaults."+place.EntryBlock(), values, byType+"{ default: "+place.Example+" }"); fe != nil {
			return fe
		}
	}
	if says {
		return nil
	}
	return &schema.FieldError{Code: diag.CodeMissingField, Field: top[0].name,
		Summary: "the policy has " + strings.Join(names, ", ") + ", no places and no defaults, so it says nothing",
		Hint:    "add one, for example " + top[0].name + ": " + top[0].example}
}
