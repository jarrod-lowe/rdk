package policy

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestAlarmsHasToSaySomething(t *testing.T) {
	type m = map[string]any
	validate := NewAlarms().Schema().Validate
	for name, tt := range map[string]struct {
		attrs m
		field string // that is wrong, or empty
	}{
		"nothing":                 {m{}, "send"},
		"send with no value":      {m{"send": m{}}, "send"},
		"no places":               {m{"send": m{"dev": false}, "places": m{}}, "places"},
		"defaults of nothing":     {m{"defaults": m{}}, "send"},
		"a default with no value": {m{"defaults": m{"place": m{}}}, "defaults.place"},
		"send":                    {m{"send": m{"dev": false}}, ""},
		"a place":                 {m{"places": m{"on-call": m{"topic": m{"default": "on-call"}}}}, ""},
		"a default":               {m{"defaults": m{"place": m{"default": "on-call"}}}, ""},
	} {
		fe := validate(tt.attrs)
		if tt.field == "" && fe != nil || tt.field != "" && (fe == nil || fe.Code != diag.CodeMissingField || fe.Field != tt.field || fe.Hint == "") {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}
