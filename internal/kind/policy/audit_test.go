package policy

import (
	"regexp"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestAuditHasToSaySomething(t *testing.T) {
	type m = map[string]any
	validate := NewAudit().Schema().Validate
	for name, tt := range map[string]struct {
		attrs m
		field string // that is wrong, or empty
	}{
		"nothing":                 {m{}, "wait_seconds"},
		"a wait with no value":    {m{"wait_seconds": m{}}, "wait_seconds"},
		"no answer with no value": {m{"when_unanswered": m{}}, "when_unanswered"},
		"no places":               {m{"wait_seconds": m{"dev": 20}, "places": m{}}, "places"},
		"a default with no value": {m{"defaults": m{"place": m{}}}, "defaults.place"},
		"a wait":                  {m{"wait_seconds": m{"dev": 20}}, ""},
		"a place":                 {m{"places": m{"x": m{"address": m{"default": "https://a.example"}}}}, ""},
		"a default":               {m{"defaults": m{"place": m{"default": "x"}}}, ""},
	} {
		fe := validate(tt.attrs)
		if tt.field == "" && fe != nil || tt.field != "" && (fe == nil || fe.Code != diag.CodeMissingField || fe.Field != tt.field || fe.Hint == "") {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

// GitHub's token goes to this address, so it has to have one meaning.
func TestTheAddressOfAnAudit(t *testing.T) {
	address := regexp.MustCompile(AuditPlaceField().Entry[0].Pattern)
	for text, good := range map[string]bool{
		"https://audit.example.com":                true,
		"https://audit.example.com/":               true,
		"https://audit.example.com:8443/rdk/v1":    true,
		"https://a.execute-api.x.amazonaws.com/p_": true,
		"http://audit.example.com/rdk":             false,
		"https://audit.example.com/rdk?key=1":      false,
		"https://audit.example.com/rdk?":           false,
		"https://audit.example.com/rdk#a":          false,
		"https://user@audit.example.com/rdk":       false,
		"https://user:word@audit.example.com/rdk":  false,
		"https://Audit.example.com":                false,
		"https://audit.example.com//x":             false,
		"https://audit.example.com\\@b.example":    false,
		"https://audit.example.com/a b":            false,
		"https://audit.example.com/\n":             false,
		"https://":                                 false,
		"https://-a.example":                       false,
		"audit.example.com/rdk":                    false,
	} {
		if address.MatchString(text) != good {
			t.Errorf("%q: %v, want %v", text, !good, good)
		}
	}
}
