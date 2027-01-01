package apply

import (
	"maps"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const healthYAML = "kind: dashboard\nname: health\ndescription: d\n"

func dashboardFiles(more map[string]string) map[string]string {
	files := map[string]string{"rdk/health.yaml": healthYAML, "rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/prod.yaml": envYAML("prod", "prod", "prod")}
	maps.Copy(files, more)
	return files
}

// It gets what every other definition has to show, and nothing of those that have nothing.
func TestADashboard(t *testing.T) {
	m := repoOf(t, dashboardFiles(map[string]string{
		"rdk/jobs.yaml":  "kind: queue\nname: jobs\ndescription: d\n",
		"rdk/rows.yaml":  "kind: dynamodb-table\nname: rows\ndescription: d\n",
		"rdk/files.yaml": servedYAML("files", ""),
	}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"source": "./modules/dashboard", "project": "demo", "environment": "${var.environment.name}",
		"name":  `${replace(replace(var.names["health"]["name"], "{account}", var.deployment.account), "{region}", var.deployment.region)}`,
		"shown": map[string]any{"jobs": "${module.jobs.dashboard}", "rows": "${module.rows.dashboard}"},
	}
	if diff := cmp.Diff(want, moduleInputs(t, m.ReadFile, "health")); diff != "" {
		t.Error(diff)
	}
	readme, err := m.ReadFile("rdk-managed/README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "\n## Dashboard\n") || !strings.Contains(string(readme), "\n- `dev`: `demo-dev-health`\n- `prod`: `demo-prod-health`\n") {
		t.Errorf("the README does not say what it is called:\n%s", readme)
	}
}

func TestWithoutADashboardNothingIsSaidOfOne(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/jobs.yaml": "kind: queue\nname: jobs\ndescription: d\n", "rdk/dev.yaml": envYAML("dev", "dev", "dev")})
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadFile("rdk-managed/terraform/modules/dashboard/main.tf"); err == nil {
		t.Error("there is a module for a dashboard")
	}
	for _, name := range []string{"rdk-managed/README.md", "rdk-managed/terraform/main.tf.json"} {
		b, err := m.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(b)), "dashboard") {
			t.Errorf("%s mentions a dashboard", name)
		}
	}
}

func TestMistakesWithADashboard(t *testing.T) {
	const jobs = "kind: queue\nname: jobs\ndescription: d\n"
	for name, tt := range map[string]struct {
		files      map[string]string
		code, file string
		says       []string
	}{
		"a second one": {map[string]string{"rdk/jobs.yaml": jobs, "rdk/other.yaml": strings.Replace(healthYAML, "health", "other", 1)},
			diag.CodeDashboardSecond, "other.yaml", []string{`"other" is a second dashboard`, `"health"`, "rdk/health.yaml"}},
		"nothing to show": {map[string]string{"rdk/files.yaml": servedYAML("files", "")},
			diag.CodeDashboardEmpty, "health.yaml", []string{`"health"`, "alarms, cdn, dynamodb-table, http-api, lambda, live-updates, queue, schedule, scheduled-tests and stepfunction"}},
		"a field": {map[string]string{"rdk/jobs.yaml": jobs, "rdk/health.yaml": healthYAML + "widgets: []\n"},
			diag.CodeUnknownField, "health.yaml", []string{"widgets"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, dashboardFiles(tt.files)), "v")
			ds := diagsOf(err)
			if len(ds) != 1 || ds[0].Code != tt.code || ds[0].File != tt.file && ds[0].File != "rdk/"+tt.file || ds[0].Hint == "" {
				t.Fatalf("%+v (%v)", ds, err)
			}
			for _, want := range tt.says {
				if !strings.Contains(ds[0].Summary+ds[0].Hint, want) {
					t.Errorf("want %q in %+v", want, ds[0])
				}
			}
		})
	}
}
