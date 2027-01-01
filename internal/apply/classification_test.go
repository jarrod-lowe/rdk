package apply

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
)

const (
	ourData    = "kind: policy/data-classification\nname: our-data\ndescription: d\nclassifications:\n  protected: { description: Mail, regions: anywhere }\n"
	plainFiles = "kind: s3-bucket\nname: files\ndescription: d\n"
)

func TestApplyWithDataClassifications(t *testing.T) {
	for name, tc := range map[string]struct {
		policy, bucket string
		codes          []string
	}{
		"classified":                  {ourData, "data_classification: protected\n", nil},
		"not classified":              {ourData, "", []string{diag.CodeNotClassified}},
		"an unknown name":             {ourData, "data_classification: proteced\n", []string{diag.CodePolicyEntryUnknown}},
		"no name at all":              {ourData, "data_classification: \"\"\n", []string{diag.CodeFieldNotIdentifier}},
		"no policy":                   {"", "data_classification: protected\n", []string{diag.CodePolicyEntryUnknown}},
		"neither":                     {"", "", nil},
		"called none":                 {strings.Replace(ourData, "protected:", "none:", 1), "data_classification: none\n", nil},
		"called as the tag says none": {strings.Replace(ourData, "protected:", policy.Unclassified+":", 1), "", []string{diag.CodeFieldBadFormat}},
		"a rule that there is not":    {strings.Replace(ourData, "Mail, regions: anywhere }", "Mail, regions: anywhere, colour: red }", 1), "", []string{diag.CodeUnknownField}},
		"no description":              {strings.Replace(ourData, "description: Mail, ", "", 1), "", []string{diag.CodeMissingField}},
		"a finding that there is not": {ourData + "findings: { too_slow: warning }\n", "", []string{diag.CodeUnknownField}},
		"the same in an exception":    {ourData + "exceptions: [{ resource: files, finding: too_slow, level: ignore, reason: Only made-up data }]\n", "", []string{diag.CodeFieldNotInChoices}},
		"one that has no exceptions":  {ourData + "exceptions: [{ resource: files, finding: not_allowed, level: ignore, reason: Only made-up data }]\n", "", []string{diag.CodeFindingNoException}},
		"a level that there is not":   {ourData + "findings: { not_classified: off }\n", "", []string{diag.CodeFieldNotInChoices}},
		"an exception with no reason": {ourData + "exceptions: [{ resource: files, finding: not_classified, level: ignore }]\n", "", []string{diag.CodeMissingField}},
		"an exception":                {ourData + "exceptions: [{ resource: files, finding: not_classified, level: ignore, reason: Only made-up data }]\n", "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			m := movesRepo(t)
			m.Files()["rdk/files.yaml"] = []byte(plainFiles + tc.bucket)
			if tc.policy != "" {
				m.Files()["rdk/our-data.yaml"] = []byte(tc.policy)
			}
			before := snapshot(m)
			_, err := applyMoves(m, false)
			if tc.codes != nil {
				wantCodes(t, err, tc.codes...)
				for p, was := range before {
					if string(m.Files()[p]) != was {
						t.Errorf("a refused apply changed %s", p)
					}
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A warning is with the others, and the apply goes on.
func TestAFindingCanBeAWarning(t *testing.T) {
	m := movesRepo(t)
	m.Files()["rdk/files.yaml"] = []byte(plainFiles)
	m.Files()["rdk/our-data.yaml"] = []byte(ourData + "findings: { not_classified: warning }\n")
	res, err := applyMoves(m, false)
	if err != nil {
		t.Fatal(err)
	}
	var found []diag.Diagnostic
	for _, w := range res.Warnings {
		if w.Code == diag.CodeNotClassified {
			found = append(found, w)
		}
	}
	if len(found) != 1 || found[0].File != "files.yaml" || !strings.Contains(found[0].Hint, "the only classification is protected") {
		t.Errorf("%+v", res.Warnings)
	}
	edit(t, m, "rdk/our-data.yaml", "warning", "ignore")
	if res, err = applyMoves(m, false); err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		if w.Code == diag.CodeNotClassified {
			t.Errorf("%+v", w)
		}
	}
}
