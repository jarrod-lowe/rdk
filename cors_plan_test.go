package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/apply"
)

// The web pages that may use each bucket are known in the plan of what rdk generates, with the
// real provider, also where they differ between environments. A bucket with none in an
// environment has no CORS configuration there. This uses the project of the golden case.
func TestTheWebPagesOfABucketInThePlan(t *testing.T) {
	t.Parallel()
	tf, work := terraformBinary(t), t.TempDir()
	copyDir(t, filepath.Join("testdata", "golden", "cors", "want"), filepath.Join(work, apply.ManagedDir))
	server := httptest.NewServer(&fakeFunctions{functions: map[string]map[string]any{}}) // it says whose account it is
	defer server.Close()
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	writeFiles(t, dir, map[string]string{
		"test_override.tf.json": sizesOverride,
		"deployment.json":       `{"deployment": {"account": "123456789012", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:rdk-alarms"}}`,
	})
	initTerraform(t, tf, dir)
	everywhere := []string{"https://admin.example.com:8443", "https://app.example.com"}
	for env, want := range map[string]map[string][]string{
		"dev":  {"files": {"http://localhost:5173", "https://app.test.example.com"}, "pictures": everywhere, "trials": {"http://[::1]:5173"}},
		"prod": {"files": {"https://app.example.com"}, "pictures": everywhere},
	} {
		plan := env + ".tfplan"
		runTerraform(t, tf, dir, "workspace", "new", env)
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-refresh=false", "-out="+plan, "-var-file=environments/"+env+".tfvars.json", "-var-file=deployment.json"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		out, err := terraformOutput(terraformCommand(tf, dir, "show", "-json", plan))
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		var doc struct {
			Changes []struct {
				Module string `json:"module_address"`
				Type   string `json:"type"`
				Change struct {
					After struct {
						Rules []struct {
							Origins []string `json:"allowed_origins"`
						} `json:"cors_rule"`
					} `json:"after"`
				} `json:"change"`
			} `json:"resource_changes"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		got := map[string][]string{}
		for _, c := range doc.Changes {
			if c.Type != "aws_s3_bucket_cors_configuration" {
				continue
			}
			for _, r := range c.Change.After.Rules {
				got[c.Module[len("module."):]] = append(got[c.Module[len("module."):]], r.Origins...)
			}
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s:\n%s", env, diff)
		}
	}
}
