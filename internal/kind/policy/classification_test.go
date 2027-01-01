package policy

import (
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestWhatADataClassificationPolicyMaySay(t *testing.T) {
	type m = map[string]any
	because := func(reason string) m {
		return m{"exceptions": []m{{"resource": "a", "finding": "not_classified", "level": "ignore", "reason": reason}}}
	}
	of := func(finding string) m {
		return m{"exceptions": []m{{"resource": "a", "finding": finding, "level": "ignore", "reason": "Only made-up data is here"}}}
	}
	regions := func(finding, level string, accepted any) m {
		e := m{"resource": "a", "finding": finding, "level": level, "reason": "Only made-up data is here"}
		if accepted != nil {
			e["accepted_regions"] = accepted
		}
		return m{"exceptions": []m{e}}
	}
	west := []string{"us-west-2"}
	for name, tc := range map[string]struct {
		attrs       m
		code, field string
	}{
		"nothing":                {m{}, diag.CodeMissingField, "classifications"},
		"empty blocks":           {m{"classifications": m{}, "findings": m{}, "findings_by_kind": m{}}, diag.CodeMissingField, "classifications"},
		"a kind with no level":   {m{"findings_by_kind": m{"cdn": m{}}}, diag.CodeMissingField, "findings_by_kind.cdn"},
		"a short reason":         {because("because"), diag.CodeFieldBadFormat, "exceptions[0].reason"},
		"a long reason":          {because(strings.Repeat("a", 201)), diag.CodeFieldBadFormat, "exceptions[0].reason"},
		"a place to fill in":     {because("<say why this is right>"), diag.CodeFieldBadFormat, "exceptions[0].reason"},
		"a reason in two lines":  {because("only made-up\ndata here"), diag.CodeFieldBadFormat, "exceptions[0].reason"},
		"a classification":       {m{"classifications": m{"internal": m{"description": "d"}}}, "", ""},
		"none, as any other":     {m{"classifications": m{"none": m{"description": "d"}}}, "", ""},
		"a level alone":          {m{"findings": m{"not_classified": "warning"}}, "", ""},
		"a level for a kind":     {m{"findings_by_kind": m{"cdn": m{"not_classified": "warning"}}}, "", ""},
		"an exception by itself": {because("Only made-up data is here"), "", ""},
		"one for a connection":   {of("not_allowed"), diag.CodeFindingNoException, "exceptions[0].finding"},
		"one for keeping":        {of("upgraded"), diag.CodeFindingNoException, "exceptions[0].finding"},
		"one for everyone":       {of("open_to_everyone"), diag.CodeFindingNoException, "exceptions[0].finding"},
		"Regions":                {regions("outside_regions", "ignore", west), "", ""},
		"Regions, as a warning":  {regions("outside_regions", "warning", west), "", ""},
		"anywhere":               {regions("outside_regions", "ignore", "anywhere"), "", ""},
		"which Regions":          {regions("outside_regions", "ignore", nil), diag.CodeMissingField, "exceptions[0].accepted_regions"},
		"stricter":               {regions("outside_regions", "error", nil), "", ""},
		"stricter, with Regions": {regions("outside_regions", "error", west), diag.CodeFieldBadFormat, "exceptions[0].accepted_regions"},
		"Regions for TLS":        {regions("tls_too_old", "ignore", west), diag.CodeFieldBadFormat, "exceptions[0].accepted_regions"},
		"TLS":                    {regions("tls_too_old", "ignore", nil), "", ""},
		"logs":                   {regions("logs_kept_too_long", "ignore", nil), "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			fe := NewClassification().Schema().Validate(tc.attrs)
			if tc.code == "" {
				if fe != nil {
					t.Fatalf("%+v", fe)
				}
				return
			}
			if fe == nil || fe.Code != tc.code || fe.Field != tc.field || fe.Summary == "" || fe.Hint == "" {
				t.Errorf("%+v, want %s at %s", fe, tc.code, tc.field)
			}
		})
	}
}

// So what the tag says of what has no classification can never be one of a project's own.
func TestNoClassificationHasTheNameOfNone(t *testing.T) {
	if regexp.MustCompile(classificationPattern).MatchString(Unclassified) {
		t.Errorf("a project can call a classification %q", Unclassified)
	}
}
