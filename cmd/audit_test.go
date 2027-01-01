package cmd

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// auditRepo is a repository with two things that are less safe than rdk's own defaults.
func auditRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/dev.yaml":    "kind: environment\nname: dev\ndescription: Development\ntype: dev\naccount: work\n",
		"rdk/photos.yaml": "kind: s3-bucket\nname: photos\ndescription: Photos <of> people & pets\naccount_local: false\n",
		"rdk/deployments/github.com/acme-org/demo.yaml": "github: { repository_id: \"1\", owner_id: \"2\" }\naws: { accounts: { work: \"111111111111\" } }\nenvironments:\n  dev: { region: ap-southeast-2 }\n",
		"hooks/before-apply":                            "#!/bin/sh\n# shellcheck disable=SC2034\nx=1\n",
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := exec.Command("git", "init", "-q")
	git.Dir = dir
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return dir
}

func TestAuditOnlyReads(t *testing.T) {
	dir := auditRepo(t)
	before := tree(t, dir)
	out, errOut, err := runSplit(t, dir, "audit")
	if err != nil || errOut != "" {
		t.Fatalf("%v\n%s", err, errOut)
	}
	want := `2 things are less safe than rdk's own defaults.

Protection turned off
  photos: account_local is false, and rdk's default is true, in dev
    rdk/photos.yaml
    no reason given

Comments
  shellcheck disable: SC2034
    hooks/before-apply:2
    no reason given

What rdk can't see
  What the hook hooks/before-apply does
`
	if out != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	if !maps.Equal(before, tree(t, dir)) {
		t.Error("rdk audit changed the repository")
	}
}

func TestAuditForAScript(t *testing.T) {
	out, _, err := runSplit(t, auditRepo(t), "audit", "--log-format=jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, "Photos <of> people & pets") {
		t.Errorf("it is not one line with the text as it is:\n%s", out)
	}
	var got struct {
		Code, Msg string
		Report    struct {
			Format      int              `json:"audit_format"`
			Definitions []map[string]any `json:"definitions"`
			Bypasses    []map[string]any `json:"bypasses"`
			Connections []map[string]any `json:"connections"`
		} `json:"audit_report"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	r := got.Report
	if got.Code != "audited" || got.Msg != "2 things are less safe than rdk's own defaults." || r.Format != 1 || len(r.Definitions) != 3 || len(r.Bypasses) != 2 || r.Connections == nil {
		t.Errorf("got %+v", got)
	}
	if reason, there := r.Bypasses[0]["reason"]; !there || reason != nil {
		t.Errorf("a bypass without a reason does not say so: %v", r.Bypasses[0])
	}
}

func TestAuditRefusesWhatIsBroken(t *testing.T) {
	dir := auditRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "rdk", "photos.yaml"), []byte("kind: s3-bucket\nname: photos\ndescription: Photos\nno_such: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, _, err := runSplit(t, dir, "audit"); err == nil || out != "" {
		t.Errorf("%v\n%s", err, out)
	}
	if _, _, err := runSplit(t, dir, "audit", "photos"); err == nil {
		t.Error("it takes an argument")
	}
}
