package pipeline

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

const (
	ownDashboard = "module.health.aws_cloudwatch_dashboard.this"
	dashboardAt  = "acme-dev-health"
	noDashboard  = "An error occurred (ResourceNotFound) when calling the GetDashboard operation: Dashboard acme-dev-health does not exist"
	// The checks of the other plans say nothing of these.
	dashboardThere, dashboardUnknown = "AWS has one of that name already", "cannot tell whether AWS has a dashboard"
)

// dashboardChange is what a plan does with a dashboard. A side with no name is not there, and one
// with "?" has a name that the plan does not know.
func dashboardChange(address, before, after string, actions ...string) string {
	side := func(name string) any {
		switch name {
		case "":
			return nil
		case "?":
			return map[string]any{"dashboard_body": "hunter2"}
		}
		return map[string]any{"dashboard_name": name, "dashboard_body": "hunter2"}
	}
	b, _ := json.Marshal(map[string]any{"address": address, "type": "aws_cloudwatch_dashboard", "change": map[string]any{"actions": actions, "before": side(before), "after": side(after)}})
	return string(b)
}

// planWithModules is a plan as terraform show has it, with where each module comes from.
func planWithModules(changes ...string) string {
	return `{"format_version": "1.2", "variables": {"deployment": {"value": {"region": "ap-southeast-2"}}},
"configuration": {"root_module": {"module_calls": {"health": {"source": "./modules/dashboard"}, "raw": {"source": "../../terraform/raw"}}}},
"resource_changes": [` + strings.Join(changes, ",") + `]}`
}

// awsSays has get-dashboard fail with these words, or find a dashboard if there are none.
func (s *sandbox) awsSays(failure string) {
	s.t.Helper()
	answer := `echo '{"DashboardName": "acme-dev-health", "DashboardBody": "hunter2"}'; exit 0`
	if failure != "" {
		answer = `echo "` + failure + `" >&2; exit 254`
	}
	body := strings.Replace(fakeAWS, `case "$*" in`, "case \"$*\" in\n*get-dashboard*) "+answer+" ;;", 1)
	if err := testfile.Write(s.bin+"/aws", []byte(body), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

// AWS makes and changes a dashboard by one call, so Terraform would replace one that is there.
func TestCheckDashboards(t *testing.T) {
	t.Parallel()
	made := dashboardChange(ownDashboard, "", dashboardAt, "create")
	for n, c := range map[string]struct {
		change, says string
		asks, stops  bool
		want         []string
	}{
		"free":                        {made, noDashboard, true, false, nil},
		"free, by its other code":     {made, strings.Replace(noDashboard, "ResourceNotFound", "DashboardNotFoundError", 1), true, false, nil},
		"free, as a newer aws has it": {made, "aws: [ERROR]: " + noDashboard, true, false, nil},
		"there": {made, "", true, true, []string{dashboardThere, dashboardAt, "Nothing has been changed", "never takes over", "perhaps on purpose", "An earlier deployment of this project", "before its state was saved",
			"Find out whose it is", "before you do anything to it", "90 days", "PutDashboard", "choose another name in the definition of health"}},
		"refused":                       {made, "An error occurred (AccessDenied) when calling the GetDashboard operation: not authorized", true, true, []string{dashboardUnknown, dashboardAt, "Nothing has been changed", "AccessDenied", "bootstrap.sh", "tags of another project"}},
		"another thing that is missing": {made, "An error occurred (ResourceNotFoundException) when calling the GetDashboard operation: x", true, true, []string{dashboardUnknown}},
		"no answer":                     {made, "Could not connect to the endpoint URL: ResourceNotFound", true, true, []string{dashboardUnknown}},
		"no words":                      {made, " ", true, true, []string{dashboardUnknown}},
		"a new name, there":             {dashboardChange(ownDashboard, "acme-dev-old", dashboardAt, "delete", "create"), "", true, true, []string{dashboardThere}},
		"a new name first, there":       {dashboardChange(ownDashboard, "acme-dev-old", dashboardAt, "create", "delete"), "", true, true, []string{dashboardThere}},
		"a new name, free":              {dashboardChange(ownDashboard, "acme-dev-old", dashboardAt, "delete", "create"), noDashboard, true, false, nil},
		"our own, made again":           {dashboardChange(ownDashboard, dashboardAt, dashboardAt, "delete", "create"), "", false, false, nil},
		"our own, changed":              {dashboardChange(ownDashboard, dashboardAt, dashboardAt, "update"), "", false, false, nil},
		"our own, the same":             {dashboardChange(ownDashboard, dashboardAt, dashboardAt, "no-op"), "", false, false, nil},
		"our own, deleted":              {dashboardChange(ownDashboard, dashboardAt, "", "delete"), "", false, false, nil},
		"a module of the project's own": {dashboardChange("module.raw.aws_cloudwatch_dashboard.this", "", "other", "create"), "", false, false, nil},
		"one inside such a module":      {dashboardChange("module.raw.module.health.aws_cloudwatch_dashboard.this[0]", "", "?", "create"), "", false, false, nil},
		"a name that is not known":      {dashboardChange(ownDashboard, "", "?", "create"), noDashboard, false, true, []string{"cannot read the plan", "Nothing has been changed"}},
	} {
		for _, script := range []string{"plan.sh", "apply.sh"} {
			t.Run(n+"/"+script, func(t *testing.T) {
				t.Parallel()
				s := newSandbox(t, sample())
				s.awsSays(c.says)
				s.set("GITHUB_ACTIONS=true", "FAKE_PLAN_JSON="+s.write("p.json", planWithModules(c.change)))
				code, out := s.run(script, "dev")
				if (code != 0) != c.stops || strings.Count(out, "::error::") != map[bool]int{true: 1}[c.stops] {
					t.Fatalf("exit %d:\n%s", code, out)
				}
				mustContain(t, "output", out, c.want...)
				mustNotContain(t, "output", out, "hunter2", "jq:", "elete it")
				if got := strings.Contains(s.log(), "aws cloudwatch get-dashboard --region ap-southeast-2 --dashboard-name "+dashboardAt+" "); got != c.asks {
					t.Errorf("asked is %v, want %v:\n%s", got, c.asks, s.log())
				}
				if script == "apply.sh" && strings.Contains(s.log(), "terraform apply") == c.stops {
					t.Errorf("calls:\n%s", s.log())
				}
			})
		}
	}
}

// One run says all that is wrong with a plan.
func TestBothChecksOfAPlanSpeak(t *testing.T) {
	t.Parallel()
	pool := poolChange{typ: ordinaryPoolType, before: "ACTIVE", actions: []string{"delete"}}
	for _, script := range []string{"plan.sh", "apply.sh"} {
		s := newSandbox(t, sample())
		s.awsSays("")
		s.set("FAKE_PLAN_JSON=" + s.write("p.json", planWithModules(dashboardChange(ownDashboard, "", dashboardAt, "create"), pool.json(t))))
		code, out := s.run(script, "dev")
		if code == 0 || strings.Contains(s.log(), "terraform apply") {
			t.Errorf("%s: exit %d:\n%s", script, code, s.log())
		}
		mustContain(t, "output", out, dashboardThere, refusedDeletion)
	}
}

// People run it too, where nothing says which repository this is.
func TestCheckDashboardsByHand(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.awsSays("")
	s.set("GITHUB_REPOSITORY=", "GITHUB_SERVER_URL=", "GITHUB_REPOSITORY_ID=", "RUNNER_TEMP=")
	code, out := s.run("check-dashboards.sh", "dev", s.write("p.json", planWithModules(dashboardChange(ownDashboard, "", dashboardAt, "create"))))
	if code != 1 || !strings.HasPrefix(out, "error: ") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	for n, plan := range map[string]string{"empty": "", "not JSON": "hunter2", "not a plan": "{}", "no modules": strings.Replace(planWithModules(dashboardChange(ownDashboard, "", dashboardAt, "create")), "module_calls", "x", 1),
		"no Region": strings.Replace(planWithModules(dashboardChange(ownDashboard, "", dashboardAt, "create")), "ap-southeast-2", "", 1)} {
		code, out := s.run("check-dashboards.sh", "dev", s.write("p.json", plan))
		if code != 1 || !strings.Contains(out, "cannot read the plan for dev") || strings.Contains(out, "hunter2") {
			t.Errorf("%s: exit %d:\n%s", n, code, out)
		}
	}
}
