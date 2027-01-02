package policy

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestAPolicyForSchemasHasToSaySomething(t *testing.T) {
	type m = map[string]any
	except := func(reason string) m {
		return m{"exceptions": []map[string]any{{"resource": "jobs", "finding": "no_schema", "level": "ignore", "reason": reason}}}
	}
	validate := NewSchemas().Schema().Validate
	for name, tt := range map[string]struct {
		attrs       m
		code, field string // of what is wrong, or empty
	}{
		"nothing":               {m{}, diag.CodeMissingField, "findings"},
		"no finding":            {m{"findings": m{}}, diag.CodeMissingField, "findings"},
		"a kind and no finding": {m{"findings_by_kind": m{"queue": m{}}}, diag.CodeMissingField, "findings_by_kind.queue"},
		"a level":               {m{"findings": m{"no_schema": "error"}}, "", ""},
		"a level for a kind":    {m{"findings_by_kind": m{"queue": m{"no_schema": "error"}}}, "", ""},
		"an exception":          {except("It is replaced next month"), "", ""},
		"a short reason":        {except("later"), diag.CodeFieldBadFormat, "exceptions[0].reason"},
		"a reason of two lines": {except("It is replaced\nnext month"), diag.CodeFieldBadFormat, "exceptions[0].reason"},
	} {
		fe := validate(tt.attrs)
		if tt.code == "" && fe != nil || tt.code != "" && (fe == nil || fe.Code != tt.code || fe.Field != tt.field || fe.Hint == "") {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}
