package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/apply"
)

// The web pages that may use each bucket, and the API, are known in the plan of what rdk generates, with the
// real provider, also where they differ between environments. A bucket with none in an
// environment has no CORS configuration there. The API has the same routes in each. This uses the project of the golden case.
func TestTheWebPagesInThePlan(t *testing.T) {
	t.Parallel()
	tf, work := terraformBinary(t), t.TempDir()
	copyDir(t, filepath.Join("testdata", "golden", "cors", "want"), filepath.Join(work, apply.ManagedDir))
	server := httptest.NewServer(newFakePools()) // it says whose account it is, too
	defer server.Close()
	writeFiles(t, work, map[string]string{".rdk/build/app.zip": "not really a zip"})
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	writeFiles(t, dir, map[string]string{
		"test_override.tf.json":      sizesOverride,
		"providers_override.tf.json": `{"provider": {"aws": [{"alias": "untagged", "access_key": "none", "secret_key": "none", "skip_credentials_validation": true, "skip_metadata_api_check": true, "max_retries": 1}]}}`,
		"deployment.json":            `{"deployment": {"account": "123456789012", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:rdk-alarms"}}`,
	})
	initTerraform(t, tf, dir)
	everywhere := []string{"https://admin.example.com:8443", "https://app.example.com"}
	routes := []string{"DELETE /v1/notes/{id}", "DELETE /v1/{path+}", "GET /openapi.json", "GET /v1/notes/{id}", "GET /v1/{path+}", "HEAD /v1/{path+}", "PATCH /v1/{path+}", "POST /v1/{path+}", "PUT /v1/{path+}"}
	for env, want := range map[string]map[string][]string{
		"dev":  {"core": {"http://localhost:5173", "https://app.test.example.com"}, "files": {"http://localhost:5173", "https://app.test.example.com"}, "pictures": everywhere, "trials": {"http://[::1]:5173"}},
		"prod": {"core": {"https://app.example.com"}, "files": {"https://app.example.com"}, "pictures": everywhere},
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
						API []struct {
							Origins []string `json:"allow_origins"`
						} `json:"cors_configuration"`
						Route  string `json:"route_key"`
						Caller string `json:"authorization_type"`
					} `json:"after"`
				} `json:"change"`
			} `json:"resource_changes"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		got := map[string][]string{}
		var gotRoutes []string
		for _, c := range doc.Changes {
			if r := c.Change.After; c.Type == "aws_apigatewayv2_route" {
				gotRoutes = append(gotRoutes, r.Route)
				if (r.Caller == "JWT") == (r.Route == "GET /openapi.json") {
					t.Errorf("%s: %s is for %s", env, r.Route, r.Caller)
				}
			}
			for _, a := range c.Change.After.API {
				got["core"] = append(got["core"], a.Origins...)
			}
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
		slices.Sort(gotRoutes)
		if diff := cmp.Diff(routes, gotRoutes); diff != "" {
			t.Errorf("%s:\n%s", env, diff)
		}
	}
}
