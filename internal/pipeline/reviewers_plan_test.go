package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Before the merge, a pull request says what GitHub has for production (DD-87). Whatever that is, the
// script itself does not fail, so that the plan is still made.
func TestThePlanSaysWhoApprovesProduction(t *testing.T) {
	t.Parallel()
	const (
		user   = `{"type": "User", "reviewer": {"login": "%"}}`
		team   = `{"type": "Team", "reviewer": {"slug": "x", "html_url": "https://github.com/orgs/%"}}`
		unsure = "rdk could not check who approves production environment `prod`"
	)
	rule := func(reviewers ...string) string {
		return `{"name": "prod", "protection_rules": [{"type": "branch_policy"}, {"type": "required_reviewers", "reviewers": [` + strings.Join(reviewers, ", ") + `]}]}`
	}
	is := func(kind, name string) string { return strings.Replace(kind, "%", name, 1) }
	cases := map[string]struct {
		file          []string // the reviewers in the deployment file
		response, err string
		missing       string // the policy, if it is not warn
		different     string
		level         string // of what it says, or empty for nothing
		want, not     []string
	}{
		"the same":                        {file: []string{"alice", "acme-org/platform"}, response: rule(is(team, "acme-org/teams/platform"), is(user, "alice"))},
		"the same but capital":            {file: []string{"Alice", "Acme-Org/Platform"}, response: rule(is(user, "aLICE"), is(team, "acme-org/teams/platform"))},
		"none anywhere":                   {response: `{"name": "prod", "protection_rules": []}`},
		"no environment, and none wanted": {err: "gh: Not Found (HTTP 404)"},
		"no environment": {file: []string{"alice"}, err: "gh: Not Found (HTTP 404)", level: "warn",
			want: []string{"production will be refused after the merge: production environment `prod` does not exist in GitHub", "rdk-managed/bootstrap/github.sh", "Enterprise"}},
		"no rules": {file: []string{"alice"}, response: `{"name": "prod"}`, level: "warn",
			want: []string{"production will be refused after the merge: production environment `prod` has no required reviewers in GitHub"}},
		"no rules, and that fails": {file: []string{"alice"}, response: `{"name": "prod", "protection_rules": []}`, missing: "fail", different: "warn", level: "fail",
			want: []string{"production will be refused"}},
		"the other setting does not count": {file: []string{"alice"}, response: `{"protection_rules": []}`, different: "fail", level: "warn"},
		"others": {file: []string{"alice", "carol"}, response: rule(is(user, "alice"), is(user, "bob"), is(team, "acme-org/teams/platform")), level: "warn",
			want: []string{"Only in the file: `carol`.", "Only on GitHub: `bob`, `acme-org/platform`."}, not: []string{"refused", "`alice`"}},
		"one more on GitHub": {file: []string{"alice"}, response: rule(is(user, "alice"), is(user, "bob")), level: "warn", want: []string{"Only on GitHub: `bob`."}, not: []string{"Only in the file"}},
		"one fewer on GitHub, and that fails": {file: []string{"alice", "bob"}, response: rule(is(user, "alice")), different: "fail", level: "fail",
			want: []string{"Only in the file: `bob`."}, not: []string{"Only on GitHub"}},
		"a team of another organisation": {file: []string{"acme-org/platform"}, response: rule(is(team, "other/teams/platform")), level: "warn",
			want: []string{"Only in the file: `acme-org/platform`.", "Only on GitHub: `other/platform`."}},
		"still asked on GitHub": {response: rule(is(user, "bob")), level: "warn", want: []string{"still asks", "Only on GitHub: `bob`.", "lists no reviewers", "never removes"}},
		"an error, which never fails": {file: []string{"alice"}, err: "gh: Resource not accessible by integration (HTTP 403)", missing: "fail", different: "fail", level: "warn",
			want: []string{unsure, "GitHub said: gh: Resource not accessible by integration (HTTP 403)"}},
		"an error with more in it": {file: []string{"alice"}, err: "gh: `x` <!-- @bob\n::error::y [z](http://x) (HTTP 500)", level: "warn", want: []string{unsure}, not: []string{"<!--", "@bob", "](", "\n::"}},
		"not JSON":                 {file: []string{"alice"}, response: "<html>", missing: "fail", level: "warn", want: []string{unsure}},
		"nothing":                  {file: []string{"alice"}, response: "", missing: "fail", level: "warn", want: []string{unsure}},
		"another shape":            {file: []string{"alice"}, response: `{"protection_rules": "x"}`, level: "warn", want: []string{unsure}},
		"a rule with no list":      {file: []string{"alice"}, response: `{"protection_rules": [{"type": "required_reviewers"}]}`, level: "warn", want: []string{unsure}},
		"another sort of reviewer": {file: []string{"alice"}, response: rule(is(user, "alice"), `{"type": "App", "reviewer": {"login": "bot"}}`), different: "fail", level: "warn", want: []string{unsure}},
		"a name that is not one":   {file: []string{"alice"}, response: rule(is(user, "a` @bob")), level: "warn", want: []string{unsure}, not: []string{"Only on GitHub", "@bob"}},
		"a team with no address":   {file: []string{"alice"}, response: rule(`{"type": "Team", "reviewer": {"slug": "platform"}}`), level: "warn", want: []string{unsure}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			spec := sample()
			for i := range spec.Environments {
				if e := &spec.Environments[i]; e.Type == "prod" {
					e.MissingReviewers, e.DifferentReviewers = "warn", "warn"
					if c.missing != "" {
						e.MissingReviewers = c.missing
					}
					if c.different != "" {
						e.DifferentReviewers = c.different
					}
				}
			}
			s := newSandbox(t, spec)
			s.changeDeployment(func(d *depDoc) {
				e := d.Environments["prod"]
				e.Reviewers = append([]string{}, c.file...)
				d.Environments["prod"] = e
			})
			s.set("FAKE_ENV_ERR="+c.err, "FAKE_ENV_RESPONSE="+s.write("env.json", c.response))
			code, out := s.run("check-reviewers.sh", "prod", "plan")
			if code != 0 {
				t.Errorf("exit %d: the plan would not be made\n%s", code, out)
			}
			mustContain(t, "calls", s.log(), "gh api repos/Acme-Org/acme/environments/prod")
			note := s.file(filepath.Join(s.tmp, "rdk-reviewers-prod.md"))
			if failed := strings.Contains(s.file(filepath.Join(s.tmp, "output")), "failed=true"); failed != (c.level == "fail") {
				t.Errorf("the job fails: %v", failed)
			}
			switch c.level {
			case "":
				if note != "" || strings.Contains(out, "::") {
					t.Errorf("it says something:\n%s\n%s", note, out)
				}
			case "warn":
				mustContain(t, "output", out, "::warning::")
				mustContain(t, "comment", note, "**Warning:** ")
				mustNotContain(t, "output", out, "::error::production")
			case "fail":
				mustContain(t, "output", out, "::error::")
				mustContain(t, "comment", note, "**Error:** ")
			}
			mustContain(t, "comment", note, c.want...)
			mustNotContain(t, "comment", note, c.not...)
			if strings.Count(note, "\n") > 1 {
				t.Errorf("more than one line:\n%s", note)
			}
		})
	}
}

func TestTheReviewerCheckOfAPlanIsForProduction(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	if code, out := s.run("check-reviewers.sh", "dev", "plan"); code != 0 || strings.Contains(s.log(), "gh ") {
		t.Errorf("%d\n%s", code, out)
	}
	if code, out := s.run("check-reviewers.sh", "prod", "other"); code == 0 {
		t.Errorf("another job is accepted\n%s", out)
	}
	// Not one that an older rdk made, as nobody then knows what the policy says.
	s.set("FAKE_ENV_RESPONSE=" + s.write("env.json", `{"protection_rules": []}`))
	code, out := s.run("check-reviewers.sh", "prod", "plan")
	if code == 0 {
		t.Error("no policy is accepted")
	}
	mustContain(t, "output", out, "has no missing_reviewers that is warn or fail")
}

// What the check found is below the heading of the comment, above a plan that worked and one that did not.
func TestThePlanCommentHasWhatTheReviewerCheckFound(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.set("GH_TOKEN=x", "PR_NUMBER=12", "GITHUB_RUN_ID=777", "FAKE_COMMENTS="+s.write("none.json", `[]`))
	const head, found = "<!-- rdk-plan:prod -->\n### Plan for `prod`\n\n", "**Warning:** nobody\n"
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(s.tmp, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("rdk-plan-prod.md", head+"Plan: 1 to add\n\nmore\n")
	put("rdk-reviewers-prod.md", found)
	if code, out := s.run("plan-comment.sh", "prod"); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	if got, want := s.file(s.calls+".body"), head+found+"\nPlan: 1 to add\n\nmore\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if code, out := s.run("plan-failed.sh", "prod"); code != 0 || strings.Contains(out, "::warning::") {
		t.Fatalf("%d\n%s", code, out)
	}
	body := s.file(s.calls + ".body")
	if !strings.HasPrefix(body, head+found+"\nThe plan failed: see ") || strings.Count(body, found) != 1 || !strings.Contains(body, "Plan: 1 to add") {
		t.Errorf("%q", body)
	}
}
