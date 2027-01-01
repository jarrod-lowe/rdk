package policy

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestAPolicyForPullRequestsHasToSaySomethingOfProduction(t *testing.T) {
	type m = map[string]any
	validate := NewPullRequest().Schema().Validate
	for name, tt := range map[string]struct {
		attrs       m
		code, field string // of what is wrong, or empty
	}{
		"nothing":              {m{}, diag.CodeMissingField, "missing_reviewers"},
		"missing, no value":    {m{"missing_reviewers": m{}}, diag.CodeMissingField, "missing_reviewers"},
		"different, no value":  {m{"missing_reviewers": m{"prod": "fail"}, "different_reviewers": m{}}, diag.CodeMissingField, "different_reviewers"},
		"for dev":              {m{"missing_reviewers": m{"dev": "fail", "prod": "fail"}}, diag.CodePolicyEntryUnused, "missing_reviewers.dev"},
		"for stage":            {m{"different_reviewers": m{"stage": "warn"}}, diag.CodePolicyEntryUnused, "different_reviewers.stage"},
		"for production":       {m{"missing_reviewers": m{"prod": "fail"}}, "", ""},
		"for every type":       {m{"different_reviewers": m{"default": "fail"}}, "", ""},
		"an environment's own": {m{"missing_reviewers": m{"prod-eu": "fail"}}, "", ""}, // internal/settings knows which there are
	} {
		fe := validate(tt.attrs)
		if tt.code == "" && fe != nil || tt.code != "" && (fe == nil || fe.Code != tt.code || fe.Field != tt.field || fe.Hint == "") {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}
