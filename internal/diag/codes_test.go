package diag

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// An error code is a contract the moment anything matches on it, so two codes
// must never collide.
func TestCodesAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range all {
		if seen[c] {
			t.Errorf("duplicate code %q", c)
		}
		seen[c] = true
	}
}

func TestCodesAreNonEmpty(t *testing.T) {
	for i, c := range all {
		if strings.TrimSpace(c) == "" {
			t.Errorf("all[%d] is empty", i)
		}
	}
}

// An undocumented error code is worse than no code: it looks like a contract
// and isn't one.
func TestEveryCodeIsDocumented(t *testing.T) {
	body, err := os.ReadFile("../../docs/errors.md")
	if err != nil {
		t.Fatalf("reading docs/errors.md: %v", err)
	}
	doc := string(body)
	for _, c := range all {
		if !strings.Contains(doc, "`"+c+"`") {
			t.Errorf("code %q is not documented in docs/errors.md", c)
		}
	}
}

// The forward check catches a code missing from the page; this catches a row
// left behind by a rename, which is the same lie in the other direction.
func TestEveryDocumentedCodeExists(t *testing.T) {
	body, err := os.ReadFile("../../docs/errors.md")
	if err != nil {
		t.Fatalf("reading docs/errors.md: %v", err)
	}
	known := map[string]bool{}
	for _, c := range all {
		known[c] = true
	}
	// Anchor on the table's first cell so prose backticks are not mistaken
	// for code rows.
	row := regexp.MustCompile("(?m)^\\| `([a-z0-9-]+)` \\|")
	for _, m := range row.FindAllStringSubmatch(string(body), -1) {
		if !known[m[1]] {
			t.Errorf("docs/errors.md documents %q, which is not a code", m[1])
		}
	}
}

func TestKnown(t *testing.T) {
	if !Known(CodeBadTypeRef) {
		t.Error("bad-type-ref should be known")
	}
	for _, c := range []string{"", "no-such-code"} {
		if Known(c) {
			t.Errorf("Known(%q) = true", c)
		}
	}
}

// IsWarning is the one registry of warning codes, and the docs page is where a
// reader looks them up: the two must agree, in both directions.
func TestIsWarningMatchesTheWarningsSectionOfTheDocs(t *testing.T) {
	body, err := os.ReadFile("../../docs/errors.md")
	if err != nil {
		t.Fatal(err)
	}
	listed := listedUnder(t, string(body), "Warnings")
	for _, c := range all {
		if got := IsWarning(c); got != listed[c] {
			t.Errorf("IsWarning(%q) = %v, but the Warnings section lists it: %v", c, got, listed[c])
		}
	}
	if IsWarning("no-such-code") {
		t.Error("an unknown code is not a warning")
	}
}

// listedUnder is the codes in the table of one section of the page.
func listedUnder(t *testing.T, doc, title string) map[string]bool {
	t.Helper()
	start := strings.Index(doc, "\n## "+title+"\n")
	if start < 0 {
		t.Fatalf("docs/errors.md has no ## %s section", title)
	}
	section := doc[start+1:]
	if end := strings.Index(section[3:], "\n## "); end >= 0 {
		section = section[:end+3]
	}
	listed := map[string]bool{}
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z0-9-]+)` \\|").FindAllStringSubmatch(section, -1) {
		listed[m[1]] = true
	}
	if len(listed) == 0 {
		t.Fatalf("found no rows under %s", title)
	}
	return listed
}

// A code whose level the project chooses is in a section of its own, and in no other, as a reader who
// finds it under Failures or Warnings would take it to be always that.
func TestTheCodesWithALevelMatchTheFindingsSectionOfTheDocs(t *testing.T) {
	body, err := os.ReadFile("../../docs/errors.md")
	if err != nil {
		t.Fatal(err)
	}
	listed := listedUnder(t, string(body), "Findings")
	for _, c := range all {
		if HasLevel(c) != listed[c] {
			t.Errorf("HasLevel(%q) = %v, but the Findings section lists it: %v", c, HasLevel(c), listed[c])
		}
		if HasLevel(c) && IsWarning(c) {
			t.Errorf("%q is always a warning, and has a level", c)
		}
	}
	for _, other := range []string{"Failures", "Warnings"} {
		for c := range listedUnder(t, string(body), other) {
			if listed[c] {
				t.Errorf("%q is under Findings and under %s", c, other)
			}
		}
	}
}

// Only such a code goes by the diagnostic's own level, and one that was forgotten is an error.
func TestTheLevelOfADiagnostic(t *testing.T) {
	for _, tc := range []struct {
		code  string
		level Level
		want  bool
	}{
		{CodeNotClassified, LevelError, false},
		{CodeNotClassified, LevelWarning, true},
		{CodeUnknownKind, LevelWarning, false}, // always an error
		{CodeSetAside, LevelError, true},       // always a warning
	} {
		if got := (Diagnostic{Code: tc.code, Level: tc.level}).IsWarning(); got != tc.want {
			t.Errorf("%s at level %d is a warning: %v, want %v", tc.code, tc.level, got, tc.want)
		}
	}
	if (Diagnostic{Code: CodeNotClassified}).IsWarning() {
		t.Error("without a level, a finding does not stop the apply")
	}
}
