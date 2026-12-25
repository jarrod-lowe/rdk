package parse

import (
	"errors"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What is designed and not built is refused as that, whatever its value, and is
// not among what the message says is valid.
func TestWhatIsPlannedIsNotSupportedYet(t *testing.T) {
	fields := []schema.Field{
		{Name: "profile", Type: schema.StringType, Required: true, Choices: []string{"invoke"}, PlannedChoices: []string{"poll"}, Example: "invoke"},
		{Name: "access", Type: schema.ObjectType, Planned: true, Default: nil},
	}
	for name, tc := range map[string]struct {
		doc         map[string]any
		code, field string
	}{
		"a planned field":           {map[string]any{"profile": "invoke", "access": 1}, diag.CodeNotSupportedYet, "c.access"},
		"a planned field, null":     {map[string]any{"profile": "invoke", "access": nil}, diag.CodeNotSupportedYet, "c.access"},
		"a planned choice":          {map[string]any{"profile": "poll"}, diag.CodeNotSupportedYet, "c.profile"},
		"an unknown field":          {map[string]any{"profile": "invoke", "acces": 1}, diag.CodeUnknownField, "c.acces"},
		"an unknown choice":         {map[string]any{"profile": "pol"}, diag.CodeFieldNotInChoices, "c.profile"},
		"neither, so nothing wrong": {map[string]any{"profile": "invoke"}, "", ""},
	} {
		got, err := ValidateSettings("f.yaml", "c", fields, tc.doc)
		if tc.code == "" {
			if _, there := got["access"]; err != nil || there {
				t.Errorf("%s: %v, %v", name, got, err)
			}
			continue
		}
		var de *diag.Error
		if !errors.As(err, &de) || de.Code != tc.code || de.Field != tc.field {
			t.Errorf("%s: %v, want %s at %s", name, err, tc.code, tc.field)
			continue
		}
		if tc.code != diag.CodeNotSupportedYet && (strings.Contains(de.Summary+de.Hint, "access") || strings.Contains(de.Summary+de.Hint, "poll")) {
			t.Errorf("%s: offers what is not supported: %s; %s", name, de.Summary, de.Hint)
		}
	}
}
