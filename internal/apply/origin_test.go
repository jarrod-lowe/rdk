package apply

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func originFiles(repo string) map[string]string {
	return map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\nrepository: " + repo + "\n" + ids,
		"rdk/dev.yaml":    devYAML,
	}
}

func runWithOrigin(t *testing.T, files map[string]string, raw string, ok bool) Result {
	t.Helper()
	res, err := RunWithOrigin(repoOf(t, files), "v", func() (string, bool) { return raw, ok })
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func originWarnings(res Result) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, w := range res.Warnings {
		if w.Code == diag.CodeRepositoryDiffersFromOrigin {
			out = append(out, w)
		}
	}
	return out
}

func TestNoWarningWhenTheRepositoryMatchesOrigin(t *testing.T) {
	for _, raw := range []string{"git@github.com:acme-org/demo.git", "https://github.com/acme-org/demo"} {
		if w := originWarnings(runWithOrigin(t, originFiles("acme-org/demo"), raw, true)); len(w) != 0 {
			t.Errorf("%s: %+v", raw, w)
		}
	}
}

func TestWarnsWhenTheRepositoryDiffersFromOrigin(t *testing.T) {
	w := originWarnings(runWithOrigin(t, originFiles("acme-org/demo"), "git@github.com:other-org/demo.git", true))
	if len(w) != 1 {
		t.Fatalf("warnings = %+v", w)
	}
	want := "rdk/config.yaml says repository: acme-org/demo, but origin is other-org/demo; the deploy roles will trust acme-org/demo"
	if w[0].Summary != want {
		t.Errorf("summary = %q, want %q", w[0].Summary, want)
	}
	if strings.Contains(w[0].Hint, "capitalisation") {
		t.Errorf("hint = %q", w[0].Hint)
	}
	if !diag.IsWarning(w[0].Code) {
		t.Error("not a warning")
	}
}

func TestCaseOnlyDifferenceSaysSo(t *testing.T) {
	w := originWarnings(runWithOrigin(t, originFiles("acme-org/demo"), "https://github.com/Acme-Org/Demo.git", true))
	if len(w) != 1 {
		t.Fatalf("warnings = %+v", w)
	}
	if !strings.Contains(w[0].Summary, "differ only in capitalisation") || !strings.Contains(w[0].Hint, "GitHub's exact capitalisation") {
		t.Errorf("diagnostic = %+v", w[0])
	}
}

func TestOriginCheckIsSkippedWhenThereIsNothingToCompare(t *testing.T) {
	cases := map[string]struct {
		files map[string]string
		raw   string
		ok    bool
	}{
		"no origin":    {originFiles("acme-org/demo"), "", false},
		"not github":   {originFiles("acme-org/demo"), "https://gitlab.com/other/demo.git", true},
		"local remote": {originFiles("acme-org/demo"), "/srv/git/other.git", true},
		"no environments": {map[string]string{
			"rdk/config.yaml": "kind: config\nname: demo\nrepository: acme-org/demo\n" + ids,
		}, "git@github.com:other-org/demo.git", true},
	}
	for name, c := range cases {
		if w := originWarnings(runWithOrigin(t, c.files, c.raw, c.ok)); len(w) != 0 {
			t.Errorf("%s: %+v", name, w)
		}
	}
}

func TestCredentialsInTheRemoteAreNeverPrinted(t *testing.T) {
	res := runWithOrigin(t, originFiles("acme-org/demo"), "https://user:tok3n@github.com/other-org/demo.git", true)
	if len(originWarnings(res)) != 1 {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
	if got := fmt.Sprintf("%+v", res); strings.Contains(got, "tok3n") || strings.Contains(got, "user:") {
		t.Errorf("credentials leaked: %s", got)
	}
	// A non-GitHub remote with credentials says nothing at all.
	res = runWithOrigin(t, originFiles("acme-org/demo"), "https://user:tok3n@gitlab.com/other-org/demo.git", true)
	if got := fmt.Sprintf("%+v", res); strings.Contains(got, "tok3n") {
		t.Errorf("credentials leaked: %s", got)
	}
}

func TestRunWithoutAnOriginDoesNotCheck(t *testing.T) {
	res, err := Run(repoOf(t, originFiles("acme-org/demo")), "v")
	if err != nil || len(originWarnings(res)) != 0 {
		t.Fatalf("%v %+v", err, res.Warnings)
	}
}

const ids = "repository_id: \"1508062318\"\nrepository_owner_id: \"41766555\"\n"
