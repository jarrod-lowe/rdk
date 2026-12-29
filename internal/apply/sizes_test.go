package apply

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestApplyRefusesASizeAndWritesNothing(t *testing.T) {
	m := movesRepo(t)
	before := snapshot(m)
	m.Files()["rdk/sizes.yaml"] = []byte("kind: policy/lambda\nname: sizes\ndescription: d\nsizes:\n  large: { memory_mb: { prod: 512 } }\n")
	_, err := applyMoves(m, false)
	wantCodes(t, err, diag.CodeSizeIncomplete)
	for p, was := range before {
		if string(m.Files()[p]) != was {
			t.Errorf("a refused apply changed %s", p)
		}
	}
	// A value has the rules of the setting itself.
	edit(t, m, "rdk/sizes.yaml", "{ prod: 512 }", "{ default: 384, prod: 64 }")
	_, err = applyMoves(m, false)
	wantCodes(t, err, diag.CodeIntOutOfRange)
	edit(t, m, "rdk/sizes.yaml", "prod: 64", "prod: 512")
	if _, err := applyMoves(m, false); err != nil {
		t.Fatal(err)
	}
	// Nothing asks for the size, so nothing that is generated has it.
	for p, text := range m.Files() {
		if strings.HasPrefix(p, "rdk-managed/") && strings.HasSuffix(p, ".json") && strings.Contains(string(text), `"settings"`) {
			t.Errorf("%s has settings", p)
		}
	}
}

func TestApplyRefusesLogRetentionThatCloudWatchDoesNotHave(t *testing.T) {
	const (
		function = "kind: lambda\nname: api\ndescription: d\ninput: { type: In }\noutput: { type: Out }\n"
		house    = "kind: policy/lambda\nname: house\ndescription: d\ndefaults:\n  log_retention_days: { default: 7, prod: %s }\n"
	)
	for name, tt := range map[string]struct {
		own, prod, field string
	}{
		"in a definition": {"log_retention_days: 8\n", "365", "log_retention_days"},
		"for ever":        {"log_retention_days: 0\n", "365", "log_retention_days"},
		"in a policy":     {"", "360", "defaults.log_retention_days.prod"},
		"both are good":   {"log_retention_days: 14\n", "365", ""},
	} {
		t.Run(name, func(t *testing.T) {
			m := movesRepo(t)
			m.Files()["go.mod"] = []byte("module example.com/x\n\ngo 1.24\n")
			m.Files()["rdk/api.yaml"] = []byte(function + tt.own)
			m.Files()["rdk/house.yaml"] = []byte(strings.Replace(house, "%s", tt.prod, 1))
			_, err := applyMoves(m, false)
			if tt.field == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantCodes(t, err, diag.CodeFieldNotInChoices)
			if !strings.Contains(err.Error(), `field "`+tt.field+`" must be one of 1, 3, 5, 7, `) {
				t.Error(err)
			}
		})
	}
}

// A warning about a bucket's settings does not stop the apply, and an error does.
func TestApplySaysWhatABucketsSettingsComeTo(t *testing.T) {
	files := func(retention string) map[string]string {
		return map[string]string{
			"rdk/dev.yaml": devYAML,
			"rdk/files.yaml": "kind: policy/s3-bucket\nname: files\ndescription: d\nretention:\n  day: { remove_after_days: { default: 1 } }\n" +
				"  week: { remove_after_days: { default: 7 } }\nstorage:\n  archive: { class: { default: glacier-instant } }\n",
			"rdk/photos.yaml": photosYAML + "storage_policy: archive\nretention_policy: day\nfolders:\n  a: { retention_policy: " + retention + " }\n",
		}
	}
	m := repoOf(t, files("day"))
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if got := warningsOf(res, diag.CodeGlacierRemovedEarly); len(got) != 1 {
		t.Errorf("warnings = %v", got)
	}
	photos := moduleInputs(t, m.ReadFile, "photos")
	if got := fmt.Sprint(photos["retention"], photos["storage"], photos["folders"]); got != "map[remove_after_days:1] map[class:glacier-instant] map[a:map[remove_after_days:1]]" {
		t.Errorf("the module gets %s", got)
	}
	_, err = Run(repoOf(t, files("week")), "v")
	wantCodes(t, err, diag.CodeFolderKeepsLonger)
}
