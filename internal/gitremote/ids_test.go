package gitremote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGH puts a gh that runs script on PATH, and returns the file its
// arguments are logged in.
func fakeGH(t *testing.T, script string) string {
	t.Helper()
	bin := t.TempDir()
	calls := filepath.Join(t.TempDir(), "calls")
	body := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\n" + script + "\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	return calls
}

func TestGitHubIDsAsksGHForTheIDs(t *testing.T) {
	calls := fakeGH(t, "printf '1508062318\\n41766555\\n'")
	repo, owner, err := GitHubIDs("jarrod-lowe/rdk-pipeline-test")
	if err != nil || repo != "1508062318" || owner != "41766555" {
		t.Fatalf("got %q, %q, %v", repo, owner, err)
	}
	got, _ := os.ReadFile(calls)
	if want := "api repos/jarrod-lowe/rdk-pipeline-test --jq .id, .owner.id\n"; string(got) != want {
		t.Errorf("gh was run as %q, want %q", got, want)
	}
}

func TestGitHubIDsFailsWithoutLeakingOutput(t *testing.T) {
	for name, script := range map[string]string{
		"gh fails":         "echo 'HTTP 401 token ghp_s3cret' >&2; exit 1",
		"not two lines":    "echo 12",
		"not numbers":      "printf 'abc\\ndef\\n'",
		"a null":           "printf 'null\\n41766555\\n'",
		"three lines":      "printf '1\\n2\\n3\\n'",
		"empty":            "true",
		"leading zero":     "printf '01\\n2\\n'",
		"tokens in output": "printf 'ghp_s3cret\\n41766555\\n'",
	} {
		t.Run(name, func(t *testing.T) {
			fakeGH(t, script)
			_, _, err := GitHubIDs("o/n")
			if err == nil {
				t.Fatal("no error")
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Errorf("the error leaks gh's output: %v", err)
			}
		})
	}
}

func TestGitHubIDsWithNoGH(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, _, err := GitHubIDs("o/n"); err == nil {
		t.Fatal("no error without gh")
	}
}

func TestGitHubIDsRefusesAnInvalidRepository(t *testing.T) {
	calls := fakeGH(t, "printf '1\\n2\\n'")
	for _, bad := range []string{"", "o", "o/n --jq x", "../x/y", "-X/n"} {
		if _, _, err := GitHubIDs(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("gh was run for an invalid repository")
	}
}
