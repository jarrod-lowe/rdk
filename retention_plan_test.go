package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/apply"
)

// A bucket's settings reach its rules in the plan of what rdk generates, also where they
// differ between environments, and every number is known then: a plan is where the author
// sees what would be removed. This uses the project of the golden case.
func TestABucketsRulesAreKnownInThePlan(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	server := httptest.NewServer(&fakeFunctions{functions: map[string]map[string]any{}})
	defer server.Close()
	work := t.TempDir()
	copyDir(t, filepath.Join("testdata", "golden", "retention", "want"), filepath.Join(work, apply.ManagedDir))
	copyDir(t, filepath.Join("testdata", "golden", "retention", "want-seeds"), work)
	writeFiles(t, work, map[string]string{".rdk/build/importer.zip": "not really a zip"})
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	writeFiles(t, dir, map[string]string{
		"test_override.tf.json": sizesOverride,
		"deployment.json":       `{"deployment": {"account": "123456789012", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:rdk-alarms"}}`,
	})
	initTerraform(t, tf, dir)

	type rule struct {
		ID     string
		Filter []struct{ Prefix string }
		Files  []struct {
			Days int `json:"days"`
		} `json:"expiration"`
		Old []struct {
			Days int `json:"noncurrent_days"`
		} `json:"noncurrent_version_expiration"`
	}
	for env, old := range map[string]int{"dev": 7, "prod": 30} {
		runTerraform(t, tf, dir, "workspace", "new", env)
		plan := "p-" + env + ".tfplan"
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-refresh=false", "-out="+plan, "-var-file=environments/"+env+".tfvars.json", "-var-file=deployment.json"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		out, err := terraformOutput(terraformCommand(tf, dir, "show", "-json", plan))
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		var doc struct {
			Changes []struct {
				Address string `json:"address"`
				Change  struct {
					After   struct{ Rule []rule } `json:"after"`
					Unknown struct {
						Rule []struct {
							Files []map[string]any `json:"expiration"`
							Old   []map[string]any `json:"noncurrent_version_expiration"`
						}
					} `json:"after_unknown"`
				} `json:"change"`
			} `json:"resource_changes"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		got := map[string]map[string]int{}
		for _, c := range doc.Changes {
			module, isRules := strings.CutSuffix(c.Address, ".aws_s3_bucket_lifecycle_configuration.this")
			if !isRules {
				continue
			}
			days := map[string]int{}
			for i, r := range c.Change.After.Rule {
				if len(r.Files) > 0 && r.ID != "markers of deleted files" {
					days["files "+r.Filter[0].Prefix] = r.Files[0].Days
				}
				if len(r.Old) > 0 {
					days["old "+r.Filter[0].Prefix] = r.Old[0].Days
				}
				for _, u := range append(c.Change.Unknown.Rule[i].Files, c.Change.Unknown.Rule[i].Old...) {
					if len(u) > 0 {
						t.Errorf("%s: %s: %s: not known in the plan: %v", env, module, r.ID, u)
					}
				}
			}
			got[strings.TrimPrefix(module, "module.")] = days
		}
		want := map[string]map[string]int{
			"photos":  {"old ": old},
			"exports": {"files ": 3, "old ": 30},
			"mail":    {"old ": old, "files purges/": 90, "files purges/now/": 3},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s:\n%s", env, diff)
		}
	}
}
