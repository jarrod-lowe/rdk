package pipeline

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/google/go-cmp/cmp"
)

// withSources is the sample with policies from other repositories.
func withSources(sources ...PolicySource) Spec {
	spec := sample()
	spec.PolicySources = sources
	return spec
}

var (
	houseRules = PolicySource{Name: "house-rules", File: "rdk/house-rules.yaml", Repository: "acme/rdk-policies", Version: "v1.9.0"}
	dataRules  = PolicySource{Name: "data-rules", File: "rdk/data.yaml", Repository: "acme-data/policies", Version: "v3.0.1"}
)

// A project that takes no policies gets nothing of this, so that nothing changes for it.
func TestPolicyVersionsAreOnlyForAProjectWithSources(t *testing.T) {
	t.Parallel()
	without, with := render(t, sample()), render(t, withSources(houseRules))
	var added []string
	for p, b := range with.managed {
		if old, ok := without.managed[p]; !ok {
			added = append(added, p)
		} else if !bytes.Equal(old, b) && p != "pipeline/environments.json" && p != "manifest.json" {
			t.Errorf("%s differs", p)
		}
	}
	slices.Sort(added)
	if want := []string{"pipeline/actions/policy-versions/action.yml", "pipeline/policy-versions.sh"}; !slices.Equal(added, want) {
		t.Errorf("added %v, want %v", added, want)
	}
	if !with.executable["pipeline/policy-versions.sh"] {
		t.Error("the script cannot be run")
	}
	if strings.Contains(string(without.managed["pipeline/environments.json"]), "policy_sources") {
		t.Error("the field is there without any")
	}
	var doc struct {
		Sources []PolicySource `json:"policy_sources"`
	}
	if err := json.Unmarshal(with.managed["pipeline/environments.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]PolicySource{houseRules}, doc.Sources); diff != "" {
		t.Error(diff)
	}
	plain, more := string(without.outside[SecurityWorkflowPath]), string(with.outside[SecurityWorkflowPath])
	mustNotContain(t, "the workflow without sources", plain, "policy-versions", "@SHARED")
	mustContain(t, "the workflow without sources", plain, "The only job here that can write")
	mustContain(t, "the workflow", more, "One of the two jobs here that can write")
	mustNotContain(t, "the workflow", more, "@SHARED", "The only job here")
	if !strings.HasSuffix(plain, "actions/rdk-release\n") || !strings.HasSuffix(more, "actions/policy-versions\n") || strings.Contains(more, "\n\n\n") {
		t.Errorf("a loose end:\n%s", more)
	}
}

func TestPolicyVersionsJob(t *testing.T) {
	t.Parallel()
	type job struct {
		Permissions map[string]string `yaml:"permissions"`
		If          string            `yaml:"if"`
		Needs       any               `yaml:"needs"`
		Concurrency struct {
			Group  string `yaml:"group"`
			Cancel bool   `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
		Steps []step `yaml:"steps"`
	}
	parse := func(spec Spec) map[string]job {
		var w struct {
			Jobs map[string]job `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(render(t, spec).outside[SecurityWorkflowPath], &w); err != nil {
			t.Fatal(err)
		}
		return w.Jobs
	}
	jobs := parse(withSources(houseRules))
	j, ok := jobs["policy-versions"]
	if !ok {
		t.Fatalf("jobs: %v", keys(jobs))
	}
	if diff := cmp.Diff(map[string]string{"contents": "read", "issues": "write"}, j.Permissions); diff != "" {
		t.Error(diff)
	}
	if j.Concurrency.Group != "policy-versions" || j.Concurrency.Cancel || jobs["rdk-release"].Concurrency.Group == j.Concurrency.Group {
		t.Errorf("concurrency = %+v", j.Concurrency)
	}
	if j.If != "" || j.Needs != nil || len(j.Steps) != 2 || j.Steps[0].Uses != jobs["rdk-release"].Steps[0].Uses ||
		j.Steps[0].With["persist-credentials"] != false || j.Steps[1].Uses != "./rdk-managed/pipeline/actions/policy-versions" {
		t.Errorf("steps = %+v", j.Steps)
	}
	delete(jobs, "policy-versions")
	if diff := cmp.Diff(parse(sample()), jobs); diff != "" {
		t.Errorf("another job differs:\n%s", diff)
	}
}

// TestActionlintAndShellcheck looks at the files that every project gets.
func TestPolicyVersionsLint(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	render(t, withSources(houseRules)).writeTo(t, dir)
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil { // for actionlint
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"actionlint", "-no-color"},
		{"shellcheck", "-x", "-P", "SCRIPTDIR", "-s", "bash", "rdk-managed/pipeline/policy-versions.sh"},
	} {
		tool, err := exec.LookPath(args[0])
		if err != nil {
			t.Logf("%s is not installed; CI installs it", args[0])
			continue
		}
		cmd := exec.Command(tool, args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", args[0], err, out)
		}
	}
}

// policySandbox has a GitHub with these tags. Each value is one of the pages of tags for each
// item, or what gh says if it fails.
func policySandbox(t *testing.T, sources []PolicySource, tags map[string][]string, issues ...issue) *sandbox {
	t.Helper()
	s := issuesSandbox(t, issues...)
	render(t, withSources(sources...)).writeTo(t, s.repo)
	s.set("TAGS=" + s.tmp)
	for repository, pages := range tags {
		var text strings.Builder
		for _, page := range pages {
			if strings.HasPrefix(page, "gh: ") {
				text.WriteString(page + "\n")
				continue
			}
			names := []map[string]string{}
			for name := range strings.FieldsSeq(page) {
				names = append(names, map[string]string{"name": strings.ReplaceAll(name, "~", "\n")})
			}
			b, err := json.Marshal(names)
			if err != nil {
				t.Fatal(err)
			}
			text.Write(append(b, '\n'))
		}
		if err := os.WriteFile(filepath.Join(s.tmp, "tags-"+strings.ReplaceAll(repository, "/", "_")), []byte(text.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func (s *sandbox) openIssues() []issue {
	return slices.DeleteFunc(s.issues(), func(i issue) bool { return i.State != "open" })
}

const (
	policyMarker = "<!-- rdk:policy-versions -->\n"
	policyTitle  = "A newer version of shared policies is out"
	notFound     = "gh: Not Found (HTTP 404)"
	broken       = "gh: Server Error (HTTP 502)"
)

func TestPolicyVersions(t *testing.T) {
	t.Parallel()
	old := byBot(1, policyTitle, policyMarker+"x")
	const house, data = "acme/rdk-policies", "acme-data/policies"
	both := []PolicySource{dataRules, houseRules}
	one := []PolicySource{houseRules}
	for name, tt := range map[string]struct {
		sources  []PolicySource
		tags     map[string][]string
		issues   []issue
		says     []string
		warnings int
		has      []string // in the open issue; with none there is to be no issue
		not      []string
	}{
		"a newer one, by number": {one, map[string][]string{house: {"v1.10.0 v1.9.0 v1.2.0"}}, nil,
			[]string{"opened issue 1"}, 0, []string{"v1.9.0", "v1.10.0"}, []string{"v1.2.0"}},
		"on a later page": {one, map[string][]string{house: {"v1.9.0 v1.8.0", "v1.0.0", "v2.0.0"}}, nil,
			[]string{"opened issue 1"}, 0, []string{"v2.0.0"}, nil},
		"the newest is in use":     {one, map[string][]string{house: {"v1.9.0 v1.8.10"}}, nil, []string{"house-rules uses v1.9.0"}, 0, nil, nil},
		"the version was taken":    {one, map[string][]string{house: {"v1.9.0"}}, []issue{old}, []string{"closed issue 1"}, 0, nil, nil},
		"newer than any tag":       {one, map[string][]string{house: {"v1.8.0"}}, []issue{old}, []string{"closed issue 1"}, 0, nil, nil},
		"no tags":                  {one, map[string][]string{house: {""}}, nil, nil, 0, nil, nil},
		"the issue says it so far": {one, map[string][]string{house: {"v2.0.0"}}, []issue{old}, []string{"changed issue 1"}, 0, []string{"v2.0.0"}, nil},
		"tags that are not versions": {one, map[string][]string{house: {
			"v2.0.0-rc.1 v2.0 2.0.0 v2.0.0+x xv2.0.0 v02.0.0 V2.0.0 v2.0.0.0 v3.0.0`x` v4.0.0;id v5.0.0$(id) v9." + strings.Repeat("9", 60) + ".0 nightly ::error::x"}}, nil,
			nil, 0, nil, nil},
		// Git has no such name, but nothing here depends on that.
		"a tag of two lines": {one, map[string][]string{house: {"x~::error::y~v1.9.1"}}, nil, nil, 0, []string{"v1.9.1"}, []string{"::error::"}},
		"two sources": {both, map[string][]string{house: {"v1.9.1"}, data: {"v4.0.0"}}, nil,
			[]string{"opened issue 1"}, 0, []string{"house-rules", "v1.9.1", "data-rules", "v4.0.0"}, nil},
		"one of two": {both, map[string][]string{house: {"v1.9.1"}, data: {"v3.0.1"}}, nil,
			nil, 0, []string{"house-rules"}, []string{"data-rules"}},
		// It was about house-rules, which is not there any more.
		"a source that was removed": {[]PolicySource{dataRules}, map[string][]string{data: {"v3.0.1"}}, []issue{old}, []string{"closed issue 1"}, 0, nil, nil},
		"private":                   {one, map[string][]string{house: {notFound}}, nil, []string{"::warning::", "cannot look", "private", house}, 1, nil, nil},
		// Otherwise an issue about the other source would never close.
		"private beside one that is taken": {both, map[string][]string{house: {notFound}, data: {"v3.0.1"}}, []issue{old}, []string{"closed issue 1"}, 1, nil, nil},
		"private beside a newer one":       {both, map[string][]string{house: {notFound}, data: {"v3.1.0"}}, nil, nil, 1, []string{"v3.1.0"}, []string{"house-rules"}},
		"GitHub does not answer":           {one, map[string][]string{house: {broken}}, []issue{old}, []string{"HTTP 502", "stays as it is"}, 1, []string{"x"}, nil},
		"it stops after a page":            {one, map[string][]string{house: {"v1.9.0", broken}}, []issue{old}, []string{"HTTP 502"}, 1, []string{"x"}, nil},
		// The issue could be about the one that did not answer.
		"no answer beside one that is taken": {both, map[string][]string{house: {broken}, data: {"v3.0.1"}}, []issue{old}, []string{"stays as it is"}, 1, []string{"x"}, nil},
		"no answer beside a newer one":       {both, map[string][]string{house: {broken}, data: {"v3.1.0"}}, []issue{old}, []string{"changed issue 1"}, 1, []string{"v3.1.0", "did not answer", "`house-rules`"}, nil},
		"GitHub's words are no command":      {one, map[string][]string{house: {"gh: 100% wrong"}}, nil, []string{"::warning::", "100%25 wrong"}, 1, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := policySandbox(t, tt.sources, tt.tags, tt.issues...)
			code, out := s.run("policy-versions.sh")
			if code != 0 || strings.Contains(out, "::error::") || strings.Count(out, "::warning::") != tt.warnings {
				t.Errorf("exit %d, want 0 and %d warnings:\n%s", code, tt.warnings, out)
			}
			mustContain(t, "the output", out, tt.says...)
			open := s.openIssues()
			if len(tt.has) == 0 {
				if len(open) != 0 {
					t.Errorf("open: %+v", open)
				}
				return
			}
			if len(open) != 1 || open[0].Title != policyTitle || !strings.HasPrefix(open[0].Body, policyMarker) {
				t.Fatalf("open: %+v\n%s", open, out)
			}
			mustContain(t, "the issue", open[0].Body, tt.has...)
			mustNotContain(t, "the issue", open[0].Body, tt.not...)
		})
	}
}

func TestThePolicyIssueSaysWhatToDo(t *testing.T) {
	t.Parallel()
	s := policySandbox(t, []PolicySource{houseRules}, map[string][]string{"acme/rdk-policies": {"v1.9.0 v2.0.0"}}, byBot(1, "rdk v9 is out", "<!-- rdk:rdk-release -->\nx"))
	if code, out := s.run("policy-versions.sh"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	issues := s.issues()
	if len(issues) != 2 || issues[0].Body != "<!-- rdk:rdk-release -->\nx" {
		t.Fatalf("it touched the issue about rdk: %+v", issues)
	}
	body := issues[1].Body
	mustContain(t, "the issue", body, "`house-rules`", "`rdk/house-rules.yaml`", "v1.9.0 is in use",
		"[v2.0.0](https://github.com/acme/rdk-policies/releases/tag/v2.0.0) is out", "https://github.com/acme/rdk-policies/compare/v1.9.0...v2.0.0")
	at := 0
	for _, step := range []string{"change `version`", "rdk fetch", "rdk apply", "git diff --cached", "open a pull request", "Read the plan"} {
		i := strings.Index(body[at:], step)
		if i < 0 {
			t.Fatalf("%q is not there, or not in its place:\n%s", step, body)
		}
		at += i
	}
	mustNotContain(t, "the issue", body, "$", `\`)
	// Nobody hears of the same thing again.
	before := s.writes()
	if code, out := s.run("policy-versions.sh"); code != 0 || !strings.Contains(out, "says it already") || s.writes() != before {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// Schemas are in the same issue, which says what it is about.
func TestTheIssueAboutSchemas(t *testing.T) {
	t.Parallel()
	mailer := PolicySource{Name: "mailer", File: "rdk/mailer.yaml", Repository: "acme/mailer", Version: "v1.0.0", What: "schemas"}
	tags := map[string][]string{"acme/rdk-policies": {"v2.0.0"}, "acme/mailer": {"v1.1.0"}}
	for kinds, sources := range map[string][]PolicySource{"schemas": {mailer}, "policies and schemas": {houseRules, mailer}} {
		s := policySandbox(t, sources, tags)
		if code, out := s.run("policy-versions.sh"); code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		open := s.openIssues()
		if len(open) != 1 || open[0].Title != "A newer version of shared "+kinds+" is out" {
			t.Fatalf("%+v", open)
		}
		mustContain(t, "the issue", open[0].Body, "takes "+kinds+" from", "`rdk/mailer.yaml`", "v1.0.0 is in use", "no longer compiles")
		if got, want := strings.Contains(open[0].Body, "a policy can change resources"), kinds != "schemas"; got != want {
			t.Errorf("with %s, the issue speaks of policies in the plan: %t, want %t", kinds, got, want)
		}
		mustNotContain(t, "the issue", open[0].Body, "$", `\`)
	}
	s := policySandbox(t, []PolicySource{{Name: "a", File: "rdk/a.yaml", Repository: "a/b", Version: "v1.0.0", What: "x"}}, tags)
	if code, out := s.run("policy-versions.sh"); code == 0 {
		t.Errorf("another sort of source is taken:\n%s", out)
	}
}

// The workflow also looks for vulnerabilities. It must not be red for something else.
func TestPolicyVersionsNeverFailForGitHub(t *testing.T) {
	t.Parallel()
	tags := map[string][]string{"acme/rdk-policies": {"v2.0.0"}}
	for _, env := range []string{"FAKE_REFUSES=GET", "FAKE_REFUSES=POST", "FAKE_HAS_ISSUES=false"} {
		s := policySandbox(t, []PolicySource{houseRules}, tags)
		s.set(env)
		if code, out := s.run("policy-versions.sh"); code != 0 || strings.Contains(out, "::error::") || strings.Count(out, "::warning::")+strings.Count(out, "::notice::") != 1 {
			t.Errorf("%s: exit %d:\n%s", env, code, out)
		}
	}
	// What rdk apply writes is not GitHub's fault.
	for _, broken := range []PolicySource{{}, {Name: "a", File: "rdk/a.yaml", Repository: "a/b/../c", Version: "v1.0.0"}, {Name: "a", File: "rdk/a.yaml", Repository: "a/b", Version: "main"}} {
		s := policySandbox(t, []PolicySource{broken}, tags)
		if code, out := s.run("policy-versions.sh"); code == 0 || !strings.Contains(out, "::error::cannot read the sources of shared policies") || s.log() != "" {
			t.Errorf("%+v: exit %d:\n%s%s", broken, code, out, s.log())
		}
	}
}
