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

// The locks of buckets are known in the plan of what rdk generates, by type of environment, as
// the warnings of a pull request read them there. This uses the project of the golden case.
func TestABucketsLockIsKnownInThePlan(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	server := httptest.NewServer(&fakeFunctions{functions: map[string]map[string]any{}})
	defer server.Close()
	work := t.TempDir()
	copyDir(t, filepath.Join("testdata", "golden", "locks", "want"), filepath.Join(work, apply.ManagedDir))
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	writeFiles(t, dir, map[string]string{
		"test_override.tf.json": sizesOverride,
		"deployment.json":       `{"deployment": {"account": "123456789012", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:on-call"}}`,
	})
	initTerraform(t, tf, dir)

	type lock struct {
		Mode string
		Days int
	}
	for env, want := range map[string]map[string]lock{
		"dev":   {"photos": {"GOVERNANCE", 1}},
		"stage": {"photos": {"GOVERNANCE", 1}, "mail": {"COMPLIANCE", 1}},
		"prod":  {"photos": {"GOVERNANCE", 30}, "mail": {"COMPLIANCE", 30}},
	} {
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
					After struct {
						Rule []struct {
							Lock []lock `json:"default_retention"`
						}
					} `json:"after"`
				} `json:"change"`
			} `json:"resource_changes"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		got := map[string]lock{}
		for _, c := range doc.Changes {
			if module, isLock := strings.CutSuffix(c.Address, ".aws_s3_bucket_object_lock_configuration.this[0]"); isLock {
				got[strings.TrimPrefix(module, "module.")] = c.Change.After.Rule[0].Lock[0]
			}
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s:\n%s", env, diff)
		}
	}
}
