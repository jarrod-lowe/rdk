package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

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
	want := `                    dev                      stage                    prod
memory_mb           384                      384                      512                      size "large" in rdk/sizes.yaml
timeout_seconds     20                       20                       20                       a default in rdk/house.yaml
alarm.errors        1                        1                        1                        rdk's own default
alarm.send          true                     true                     true                     rdk's own default
$logs.keep_days     30                       30                       30                       rdk's own default
$logs.lowest_level  info                     info                     info                     rdk's own default
$traces.record      true                     true                     true                     rdk's own default
versions_kept       10                       10                       10                       rdk's own default
rollout             quick                    careful                  careful                  rdk's own default
rollout.strategy    canary                   canary                   canary                   rdk's own default
rollout.steps       0%                       0%, 10%, 50%             0%, 10%, 50%             rdk's own default
alarm.topic         on-call in 555555555555  on-call in 555555555555  on-call in 555555555555  from rdk/deployments/github.com/acme-org/defaults.yaml
`
	if out != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	if !maps.Equal(before, tree(t, dir)) {
		t.Error("rdk explain changed the repository")
	}
}

// explainRecords runs rdk explain for a script, and returns each record by its setting
// and type of environment.
func explainRecords(t *testing.T, dir string, args ...string) map[string]map[string]any {
	t.Helper()
	out, _, err := runSplit(t, dir, append([]string{"explain", "--log-format=jsonl"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	records := map[string]map[string]any{}
	for line := range strings.Lines(out) {
		var got map[string]any
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			t.Fatal(err)
		}
		delete(got, "msg")
		delete(got, "level")
		records[fmt.Sprint(got["setting"], " ", got["type"])] = got
	}
	return records
}

func TestExplainForAScript(t *testing.T) {
	dir := explainRepo(t)
	if got := explainRecords(t, dir, "thumbnailer"); len(got) != 36 {
		t.Errorf("%d records, want one for each setting in each environment", len(got))
	}
	got := explainRecords(t, dir, "thumbnailer", "prod")
	if len(got) != 12 {
		t.Errorf("%d records, want one for each setting", len(got))
	}
	want := map[string]any{"code": "explained", "resource": "thumbnailer", "setting": "memory_mb", "environment": "prod", "type": "prod",
		"value": 512.0, "source": "rdk/sizes.yaml", "key": "prod", "size": "large",
		"in_place_of": []any{map[string]any{"value": 256.0, "source": "rdk/house.yaml", "key": "prod"}, map[string]any{"value": 128.0}}}
	if diff := cmp.Diff(want, got["memory_mb prod"]); diff != "" {
		t.Error(diff)
	}
}

func TestExplainArguments(t *testing.T) {
	for _, args := range [][]string{{"explain"}, {"explain", "labeller", "dev", "prod"}, {"explain", "labeller", ""}} {
		_, err := run(t, explainRepo(t), args...)
		var d *diag.Error
		if !errors.As(err, &d) || diag.ExitCode(err) != 1 {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// A script must not find a value where rdk apply would refuse the environment.
func TestExplainASizeWithNoValueForAScript(t *testing.T) {
	dir := explainRepo(t)
	for _, env := range []string{"dev", "stage", "prod"} {
		if err := os.Remove(filepath.Join(dir, "rdk", env+".yaml")); err != nil {
			t.Fatal(err)
		}
	}
	policy := "kind: policy/lambda\nname: sizes\ndescription: d\nsizes:\n  large: { memory_mb: { dev: 256 } }\n"
	if err := os.WriteFile(filepath.Join(dir, "rdk", "sizes.yaml"), []byte(policy), 0o644); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"code": "explained", "resource": "thumbnailer", "setting": "memory_mb", "type": "stage",
		"source": "rdk/sizes.yaml", "size": "large", "in_place_of": []any{}}
	if diff := cmp.Diff(want, explainRecords(t, dir, "thumbnailer")["memory_mb stage"]); diff != "" {
		t.Error(diff)
	}
}
