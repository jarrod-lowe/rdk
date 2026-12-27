package cmd

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// tree is every file in dir with what is in it.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			out[p] = "directory"
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func explainRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "rdk"), os.DirFS("../testdata/golden/defaults/rdk")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestExplainOnlyReads(t *testing.T) {
	dir := explainRepo(t)
	before := tree(t, dir)
	out, errOut, err := runSplit(t, dir, "explain", "thumbnailer")
	if err != nil || errOut != "" {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if want := "memory_mb is 384 in dev and stage: size \"large\" in rdk/sizes.yaml, under default, in place of 128 (rdk's own default)\n"; !strings.Contains(out, want) {
		t.Errorf("want %q in\n%s", want, out)
	}
	if !maps.Equal(before, tree(t, dir)) {
		t.Error("rdk explain changed the repository")
	}
}

func TestExplainForAScript(t *testing.T) {
	out, _, err := runSplit(t, explainRepo(t), "explain", "labeller", "--log-format=jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(out) {
		var got map[string]any
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			t.Fatal(err)
		}
		if got["setting"] == "log_retention_days" && got["environments"] == "prod" {
			if got["code"] != "explained" || got["value"] != 365.0 || got["source"] != "rdk/house.yaml" || got["key"] != "prod" || got["resource"] != "labeller" {
				t.Errorf("%v", got)
			}
			return
		}
	}
	t.Errorf("no line for production\n%s", out)
}

func TestExplainNeedsOneResource(t *testing.T) {
	for _, args := range [][]string{{"explain"}, {"explain", "a", "b"}} {
		_, err := run(t, explainRepo(t), args...)
		var d *diag.Error
		if !errors.As(err, &d) || diag.ExitCode(err) != 1 {
			t.Errorf("%v: %v", args, err)
		}
	}
}
