package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// poolChange is one change of a user pool that a module makes, as terraform show -json has
// it. before is the pool's protection in the state: "ACTIVE", "INACTIVE" or, to leave it
// out, "".
type poolChange struct {
	typ, before, after string
	actions            []string
	// properties is in place of the state's own.
	properties any
}

const (
	cloudControlType = "aws_cloudcontrolapi_resource"
	ordinaryPoolType = "aws_cognito_user_pool"
	poolAddress      = "module.people." + cloudControlType + ".this"
)

func (c poolChange) json(t *testing.T) string {
	t.Helper()
	side := func(protection string) map[string]any {
		props := map[string]any{"UserPoolName": "hunter2"}
		if c.typ == ordinaryPoolType {
			props["deletion_protection"] = nil
			if protection != "" {
				props["deletion_protection"] = protection
			}
			return props
		}
		if protection != "" {
			props["DeletionProtection"] = protection
		}
		text, err := json.Marshal(props)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"type_name": "AWS::Cognito::UserPool", "desired_state": string(text), "properties": string(text)}
	}
	change := map[string]any{"actions": c.actions, "before": nil, "after": nil}
	if c.actions[0] != "create" || len(c.actions) > 1 {
		before := side(c.before)
		if c.properties != nil {
			before["properties"] = c.properties
			before["desired_state"] = `{"DeletionProtection": "INACTIVE"}`
		}
		change["before"] = before
	}
	if c.actions[0] != "delete" || len(c.actions) > 1 {
		change["after"] = side(c.after)
	}
	b, err := json.Marshal(map[string]any{"address": "module.people." + c.typ + ".this", "type": c.typ, "change": change})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func planOf(changes ...string) string {
	return `{"format_version": "1.2", "resource_changes": [` + strings.Join(changes, ",") + `]}`
}

const refusedDeletion = "deletes or replaces a Cognito user pool"

// AWS protects only the pool, so a plan that deletes it stops before its apps and login
// address are gone. What counts is the protection that AWS has now.
func TestCheckDeletions(t *testing.T) {
	t.Parallel()
	const unknown = "the plan does not say"
	for name, c := range map[string]struct {
		change  poolChange
		refused bool
		unknown bool
	}{
		"protected, deleted":               {poolChange{before: "ACTIVE", actions: []string{"delete"}}, true, false},
		"unprotected, deleted":             {poolChange{before: "INACTIVE", actions: []string{"delete"}}, false, false},
		"protected, changed":               {poolChange{before: "ACTIVE", after: "ACTIVE", actions: []string{"update"}}, false, false},
		"protected, replaced":              {poolChange{before: "ACTIVE", after: "ACTIVE", actions: []string{"delete", "create"}}, true, false},
		"protected, replaced, new first":   {poolChange{before: "ACTIVE", after: "ACTIVE", actions: []string{"create", "delete"}}, true, false},
		"replaced by an unprotected one":   {poolChange{before: "ACTIVE", after: "INACTIVE", actions: []string{"delete", "create"}}, true, false},
		"unprotected, replaced":            {poolChange{before: "INACTIVE", after: "ACTIVE", actions: []string{"delete", "create"}}, false, false},
		"protection turned off":            {poolChange{before: "ACTIVE", after: "INACTIVE", actions: []string{"update"}}, false, false},
		"made":                             {poolChange{after: "ACTIVE", actions: []string{"create"}}, false, false},
		"not changed":                      {poolChange{before: "ACTIVE", after: "ACTIVE", actions: []string{"no-op"}}, false, false},
		"left to AWS":                      {poolChange{before: "ACTIVE", actions: []string{"forget"}}, false, false},
		"not said, deleted":                {poolChange{actions: []string{"delete"}}, true, true},
		"not said, changed":                {poolChange{after: "ACTIVE", actions: []string{"update"}}, false, false},
		"a value nobody knows, deleted":    {poolChange{before: "hunter2", actions: []string{"delete"}}, true, true},
		"AWS says more than was asked for": {poolChange{typ: cloudControlType, actions: []string{"delete"}, properties: `{"DeletionProtection": "ACTIVE"}`}, true, false},
		"properties are not JSON":          {poolChange{typ: cloudControlType, actions: []string{"delete"}, properties: "hunter2"}, true, true},
		"properties are not an object":     {poolChange{typ: cloudControlType, actions: []string{"delete"}, properties: `"hunter2"`}, true, true},
	} {
		types := []string{cloudControlType, ordinaryPoolType}
		if c.change.typ != "" {
			types = []string{c.change.typ}
		}
		for _, typ := range types {
			t.Run(name+"/"+typ, func(t *testing.T) {
				s := newSandbox(t, sample())
				c.change.typ = typ
				code, out := s.run("check-deletions.sh", "dev", s.write("p.json", planOf(c.change.json(t))))
				mustNotContain(t, "output", out, "hunter2", "jq:")
				if !c.refused {
					if code != 0 || strings.Contains(out, "::") {
						t.Fatalf("exit %d:\n%s", code, out)
					}
					return
				}
				if code != 1 || strings.Count(out, "::error::") != 1 {
					t.Fatalf("exit %d:\n%s", code, out)
				}
				mustContain(t, "message", out, refusedDeletion, "The plan for dev", "module.people."+typ+".this", "Nothing has been changed", "deletion_protection: false", "deploy", "Then remove")
				if strings.Contains(out, unknown) != c.unknown {
					t.Errorf("says that it does not know = %v, want %v:\n%s", !c.unknown, c.unknown, out)
				}
			})
		}
	}
}

func TestCheckDeletionsLooksAtUserPoolsOnly(t *testing.T) {
	t.Parallel()
	protected := poolChange{typ: cloudControlType, before: "ACTIVE", actions: []string{"delete"}}.json(t)
	for name, c := range map[string]struct {
		plan string
		want []string // nothing: it passes
		not  []string
	}{
		"no changes at all":               {`{"format_version": "1.2"}`, nil, nil},
		"no pool":                         {planJSON, nil, nil},
		"another type of Cloud Control's": {planOf(strings.ReplaceAll(protected, "AWS::Cognito::UserPool", "AWS::Cognito::UserPoolClient")), nil, nil},
		"every one is named, and no other": {planOf(protected,
			strings.ReplaceAll(protected, "module.people", "module.staff"),
			strings.ReplaceAll(poolChange{typ: ordinaryPoolType, before: "INACTIVE", actions: []string{"delete"}}.json(t), "module.people", "module.old")),
			[]string{poolAddress, "module.staff." + cloudControlType + ".this"}, []string{"module.old"}},
		"an address is only text": {planOf(strings.ReplaceAll(protected, "module.people", `module.p[\"a\n::set-env name=X::%0Ay\"]`)), []string{"::error::"}, []string{"\n::set-env", "%0Ay"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			code, out := s.run("check-deletions.sh", "dev", s.write("p.json", c.plan))
			if (code != 0) != (c.want != nil) {
				t.Errorf("exit %d:\n%s", code, out)
			}
			mustContain(t, "output", out, c.want...)
			mustNotContain(t, "output", out, append(c.not, "hunter2")...)
		})
	}
}

// A plan that can't be read says nothing about pools, so it does not pass.
func TestCheckDeletionsRefusesWhatIsNoPlan(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"empty": "", "cut short": `{"format_version": "1.2", "hunter2`, "not a plan": `{"resource_changes": []}`, "a list": `["hunter2"]`,
		"changes of another form": `{"format_version": "1.2", "resource_changes": "hunter2"}`,
		"actions of another form": `{"format_version": "1.2", "resource_changes": [{"change": {"actions": "hunter2"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			code, out := s.run("check-deletions.sh", "dev", s.write("p.json", text))
			if code != 1 {
				t.Errorf("exit %d", code)
			}
			mustContain(t, "message", out, "::error::", "cannot read the plan for dev", "Nothing has been changed")
			mustNotContain(t, "message", out, "hunter2", "jq:")
		})
	}
}

// noPlansLeft checks that no plan is left on the runner, as it can hold sensitive values.
func noPlansLeft(t *testing.T, s *sandbox) {
	t.Helper()
	for _, pattern := range []string{"*.tfplan", "rdk-plan-*.json", "rdk-apply-*"} {
		left, err := filepath.Glob(filepath.Join(s.tmp, pattern))
		if err != nil {
			t.Fatal(err)
		}
		if len(left) != 0 {
			t.Errorf("left behind: %q", left)
		}
	}
}

func TestApplyStopsBeforeAProtectedPoolIsDeleted(t *testing.T) {
	t.Parallel()
	for protection, refused := range map[string]bool{"ACTIVE": true, "INACTIVE": false} {
		t.Run(protection, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.set("FAKE_PLAN_JSON=" + s.write("p.json", planOf(poolChange{typ: cloudControlType, before: protection, actions: []string{"delete"}}.json(t))))
			code, out := s.run("apply.sh", "dev")
			if (code != 0) != refused || strings.Contains(out, refusedDeletion) != refused {
				t.Errorf("exit %d:\n%s", code, out)
			}
			if strings.Contains(s.log(), "terraform apply") == refused {
				t.Errorf("calls:\n%s", s.log())
			}
			mustNotContain(t, "output", out, "hunter2")
			noPlansLeft(t, s)
		})
	}
}

func TestNoPlanIsLeftAfterAFailure(t *testing.T) {
	t.Parallel()
	for _, script := range []string{"apply.sh", "plan.sh"} {
		for _, step := range []string{"plan", "show", "apply"} {
			if script == "plan.sh" && step == "apply" {
				continue
			}
			t.Run(script+" "+step, func(t *testing.T) {
				s := newSandbox(t, sample())
				s.set("FAKE_TF_FAIL="+step, "FAKE_TF_STATUS=3", "FAKE_TF_STDERR="+s.write("stderr", "Error: no\n"))
				if code, out := s.run(script, "dev"); code != 3 {
					t.Errorf("exit %d, want terraform's 3:\n%s", code, out)
				}
				if step != "apply" {
					mustNotContain(t, "calls", s.log(), "terraform apply")
				}
				noPlansLeft(t, s)
			})
		}
	}
}

// The plan that a deployment makes is made with the apply role, so what is said of a refusal
// is about that one.
func TestAdviceAboutAnAppliesOwnPlan(t *testing.T) {
	t.Parallel()
	const refused = "Error: reading it: api error AccessDenied: User: u is not authorized to perform: events:DescribeRule on resource: r because no identity-based policy allows it\n\n  with module.jobs.x.y,\n"
	s := newSandbox(t, sample())
	s.set("FAKE_TF_FAIL=plan", "FAKE_TF_STDERR="+s.write("stderr", refused))
	s.write("rdk-managed/terraform/main.tf.json", `{"module": {}}`)
	_, out := s.run("apply.sh", "dev")
	mustContain(t, "a definition that is gone", out, "definition jobs is gone")

	s.write("rdk-managed/terraform/main.tf.json", `{"module": {"jobs": {}}}`)
	s.write("terraform/jobs/main.tf", "")
	_, out = s.run("apply.sh", "dev")
	mustContain(t, "the advice", out, "The deploy role may not do events:DescribeRule")
	mustNotContain(t, "the advice", out, "The plan role")
}

// A pull request's plan fails too, and people still see what it would do.
func TestPlanOfAProtectedPoolsDeletionFailsWithItsSummary(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.set("FAKE_PLAN_JSON="+s.write("p.json", planOf(poolChange{typ: cloudControlType, before: "ACTIVE", actions: []string{"delete"}}.json(t))),
		"GH_TOKEN=x", "PR_NUMBER=12", "GITHUB_RUN_ID=777", "FAKE_COMMENTS="+s.write("comments.json", "[]"))
	code, out := s.run("plan.sh", "dev")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
	mustContain(t, "message", out, refusedDeletion)
	mustContain(t, "summary", s.file(filepath.Join(s.tmp, "rdk-plan-dev.md")), "- `"+poolAddress+"` (destroy)")
	noPlansLeft(t, s)

	// The step that comments a plan does not run after a failure. This one does.
	if code, out := s.run("plan-failed.sh", "dev"); code != 0 || strings.Contains(out, "::warning::") {
		t.Fatalf("plan-failed.sh: %d\n%s", code, out)
	}
	body := s.file(s.calls + ".body")
	mustContain(t, "comment", body, "<!-- rdk-plan:dev -->\n### Plan for `dev`\n\nThe plan failed: see https://github.com/Acme-Org/acme/actions/runs/777", "- `"+poolAddress+"` (destroy)")
	if n := strings.Count(body, "### Plan for"); n != 1 {
		t.Errorf("%d headings:\n%s", n, body)
	}
	if _, err := os.Stat(filepath.Join(s.repo, "rdk-managed", "pipeline", "check-deletions.sh")); err != nil {
		t.Error(err)
	}
}
