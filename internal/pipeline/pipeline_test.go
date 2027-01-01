package pipeline

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// sample is the definitions of three environments, one of them production
// (sampleDeployment, in deployment_test.go, is where they run).
func sample() Spec {
	env := func(name, typ, account string) Environment {
		return Environment{
			Name: name, Type: typ, AccountName: account,
			StateKey: "acme/" + name + "/terraform.tfstate",
			Stack:    "acme-" + name + "-rdk-bootstrap", RolesTemplateSHA256: testRolesHash, RolesVersion: testRolesVersion,
			PlanRole: "acme-" + name + "-rdk-plan", ApplyRole: "acme-" + name + "-rdk-apply",
			RolePath: "/rdk/acme/" + name + "/", Boundary: "acme-" + name + "-rdk-boundary", ParameterPath: "/acme/" + name + "/",
			PublishedPath: "/published/" + name + "/", ProjectPublishedPath: "/published/" + name + "/acme/",
		}
	}
	return Spec{Project: "acme", Checks: []codecheck.Name{codecheck.GoTest}, Environments: []Environment{
		env("stage", "stage", "workloads-dev"),
		env("prod", "prod", "workloads-prod"),
		env("dev", "dev", "workloads-dev"),
	}}
}

const testRolesVersion = 7

const testRolesHash = "c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00"

// rendered is the files Add produces: managed ones relative to the managed
// directory, outside ones by repo-relative path.
type rendered struct {
	managed, outside map[string][]byte
	executable       map[string]bool // managed paths
}

func render(t *testing.T, spec Spec) rendered {
	t.Helper()
	set := repofs.NewFileSet()
	set.AllowOutside(WorkflowPath, SecurityWorkflowPath)
	if err := Add(set, spec); err != nil {
		t.Fatal(err)
	}
	out := rendered{outside: set.OutsideFiles(), managed: map[string][]byte{}, executable: map[string]bool{}}
	m := manifest.Manifest{RdkVersion: "test", OutsideFiles: map[string]string{}}
	for p, b := range out.outside {
		m.OutsideFiles[p] = manifest.Hash(b)
	}
	if err := set.JSON(repofs.Managed("manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	mem := repofs.NewMem()
	if err := mem.Materialize("rdk-managed", set); err != nil {
		t.Fatal(err)
	}
	for p, b := range mem.Files() {
		rel, ok := strings.CutPrefix(p, "rdk-managed/")
		if !ok {
			continue
		}
		out.managed[rel] = b
		if mode, _ := mem.Mode(p); mode&0o111 != 0 {
			out.executable[rel] = true
		}
	}
	return out
}

// writeTo writes the rendered tree under dir, as a repository checkout would
// have it.
func (r rendered) writeTo(t *testing.T, dir string) {
	t.Helper()
	put := func(rel string, b []byte, exec bool) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := fs.FileMode(0o644)
		if exec {
			mode = 0o755
		}
		if err := testfile.Write(p, b, mode); err != nil {
			t.Fatal(err)
		}
	}
	for p, b := range r.managed {
		put("rdk-managed/"+p, b, r.executable[p])
	}
	for p, b := range r.outside {
		put(p, b, false)
	}
}

func TestNoEnvironmentsWritesNothing(t *testing.T) {
	t.Parallel()
	r := render(t, Spec{Project: "acme"})
	if len(r.managed) != 1 /* the manifest */ || len(r.outside) != 0 {
		t.Errorf("wrote managed %v, outside %v, want nothing", keys(r.managed), keys(r.outside))
	}
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestWorkflowIsIdenticalWhateverTheEnvironments(t *testing.T) {
	t.Parallel()
	one := Spec{Project: "x", Environments: sample().Environments[:1]}
	more := render(t, sample())
	if !bytes.Equal(render(t, one).outside[WorkflowPath], more.outside[WorkflowPath]) {
		t.Error("the workflow differs between repositories")
	}
	if !bytes.Equal(more.outside[WorkflowPath], workflow) {
		t.Error("the workflow is not the embedded skeleton")
	}
	if got := keys(more.outside); !slices.Equal(got, []string{SecurityWorkflowPath, WorkflowPath}) {
		t.Errorf("outside files = %v, want only the workflows", got)
	}
}

func TestAddingAnEnvironmentChangesOnlyTheManagedDirectory(t *testing.T) {
	t.Parallel()
	before := sample()
	after := sample()
	after.Environments = append(after.Environments, Environment{
		Name: "sandbox", Type: "dev", AccountName: "workloads-dev",
		StateKey: "acme/sandbox/terraform.tfstate",
	})
	a, b := render(t, before), render(t, after)
	if diff := cmp.Diff(a.outside, b.outside); diff != "" {
		t.Errorf("adding an environment changed an outside file:\n%s", diff)
	}
	var changed []string
	for p := range b.managed {
		if !bytes.Equal(a.managed[p], b.managed[p]) {
			changed = append(changed, p)
		}
	}
	slices.Sort(changed)
	if !slices.Equal(changed, []string{"pipeline/environments.json"}) {
		t.Errorf("changed managed files = %v, want only environments.json", changed)
	}
}

func TestEnvironmentsJSON(t *testing.T) {
	t.Parallel()
	r := render(t, sample())
	var doc map[string]any
	if err := json.Unmarshal(r.managed["pipeline/environments.json"], &doc); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string][]string{
		"all": {"dev", "prod", "stage"}, "first_wave": {"dev", "stage"}, "production": {"prod"},
	} {
		var got []string
		for _, v := range doc[key].([]any) {
			got = append(got, v.(string))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}
	prod := doc["environments"].([]any)[1].(map[string]any)
	for k, want := range map[string]any{
		"name": "prod", "type": "prod", "account_name": "workloads-prod",
		"state_key": "acme/prod/terraform.tfstate", "stack": "acme-prod-rdk-bootstrap",
		"roles_template_sha256": testRolesHash, "roles_version": float64(testRolesVersion),
		"plan_role": "acme-prod-rdk-plan", "apply_role": "acme-prod-rdk-apply",
	} {
		if prod[k] != want {
			t.Errorf("prod %s = %v, want %v", k, prod[k], want)
		}
	}
	// No environment of a kind: the list is still an array, never null.
	only := render(t, Spec{Project: "a", Environments: sample().Environments[:1]})
	if !strings.Contains(string(only.managed["pipeline/environments.json"]), `"production": []`) {
		t.Errorf("an empty list is not []: %s", only.managed["pipeline/environments.json"])
	}
}

func TestRoleARNPartition(t *testing.T) {
	t.Parallel()
	for region, want := range map[string]string{
		"ap-southeast-2": "arn:aws:iam::1:role/r", "us-gov-west-1": "arn:aws-us-gov:iam::1:role/r", "cn-north-1": "arn:aws-cn:iam::1:role/r",
	} {
		if got := RoleARN(region, "1", "r"); got != want {
			t.Errorf("%s: %s, want %s", region, got, want)
		}
	}
}

func TestEnvironmentsDoNotDependOnOrder(t *testing.T) {
	t.Parallel()
	want := render(t, sample()).managed["pipeline/environments.json"]
	rng := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		s := sample()
		rng.Shuffle(len(s.Environments), func(i, j int) { s.Environments[i], s.Environments[j] = s.Environments[j], s.Environments[i] })
		if got := render(t, s).managed["pipeline/environments.json"]; !bytes.Equal(got, want) {
			t.Fatalf("environments.json depends on order:\n%s", got)
		}
	}
}

func TestUnknownTypeIsRefused(t *testing.T) {
	t.Parallel()
	s := sample()
	s.Environments[0].Type = "qa"
	if err := Add(repofs.NewFileSet(), s); err == nil {
		t.Error("an environment of an unknown type was accepted")
	}
}

func TestTerraformVersionIsPinnedAndAtLeast1_10(t *testing.T) {
	t.Parallel()
	m := regexp.MustCompile(`^1\.(\d+)\.\d+$`).FindStringSubmatch(TerraformVersion)
	if m == nil {
		t.Fatalf("TerraformVersion %q is not an exact 1.x.y", TerraformVersion)
	}
	if minor, _ := strconv.Atoi(m[1]); minor < 10 {
		t.Errorf("TerraformVersion %s is before 1.10, which the S3 backend's use_lockfile needs", TerraformVersion)
	}
	r := render(t, sample())
	for _, a := range []string{"plan", "apply"} {
		text := string(r.managed["pipeline/actions/"+a+"/action.yml"])
		if strings.Contains(text, "@TERRAFORM") || !strings.Contains(text, "install-terraform.sh\" "+TerraformVersion+" "+TerraformSHA256+"'") {
			t.Errorf("%s action does not install Terraform %s with its hash", a, TerraformVersion)
		}
	}
}

func TestScriptsAreExecutableAndActionsAreNot(t *testing.T) {
	t.Parallel()
	r := render(t, sample())
	for p := range r.managed {
		if !strings.HasPrefix(p, "pipeline/") {
			continue
		}
		wantExec := strings.HasSuffix(p, ".sh") && !slices.Contains([]string{"lib.sh", "checks-lib.sh", "packages-lib.sh", "settings-lib.sh", "tests-lib.sh"}, path.Base(p))
		if r.executable[p] != wantExec {
			t.Errorf("%s executable = %v, want %v", p, r.executable[p], wantExec)
		}
	}
}

// --- the workflow and the actions, parsed ---

type step struct {
	ID              string            `yaml:"id"`
	ContinueOnError bool              `yaml:"continue-on-error"`
	If              string            `yaml:"if"`
	Uses            string            `yaml:"uses"`
	Run             string            `yaml:"run"`
	Shell           string            `yaml:"shell"`
	With            map[string]any    `yaml:"with"`
	Env             map[string]string `yaml:"env"`
}

type job struct {
	Needs       any               `yaml:"needs"`
	If          string            `yaml:"if"`
	Environment string            `yaml:"environment"`
	Permissions map[string]string `yaml:"permissions"`
	Strategy    struct {
		FailFast bool           `yaml:"fail-fast"`
		Matrix   map[string]any `yaml:"matrix"`
	} `yaml:"strategy"`
	Outputs map[string]string `yaml:"outputs"`
	Steps   []step            `yaml:"steps"`
}

type workflowDoc struct {
	On          map[string]map[string]any `yaml:"on"`
	Permissions map[string]string         `yaml:"permissions"`
	Concurrency map[string]any            `yaml:"concurrency"`
	Jobs        map[string]job            `yaml:"jobs"`
}

func parseWorkflow(t *testing.T) workflowDoc {
	t.Helper()
	var w workflowDoc
	if err := yaml.Unmarshal(workflow, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

func needs(j job) []string {
	switch v := j.Needs.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, n := range v {
			out = append(out, n.(string))
		}
		slices.Sort(out)
		return out
	}
	return nil
}

func TestWorkflowTriggersAndPermissions(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	for _, ev := range []string{"pull_request", "push"} {
		if got := w.On[ev]["branches"]; fmt.Sprint(got) != "[main]" {
			t.Errorf("%s branches = %v, want [main]", ev, got)
		}
	}
	if _, byHand := w.On["workflow_dispatch"]; len(w.On) != 3 || !byHand {
		t.Errorf("triggers = %v, want pull_request, push and workflow_dispatch only", w.On)
	}
	if len(w.Permissions) != 0 {
		t.Errorf("top-level permissions = %v, want none", w.Permissions)
	}
	if g, _ := w.Concurrency["group"].(string); !strings.Contains(g, "github.ref") {
		t.Errorf("concurrency group %q is not per ref", g)
	}
	// Applies on main are never cancelled in progress; pull request runs are.
	if c, _ := w.Concurrency["cancel-in-progress"].(string); !strings.Contains(c, "pull_request") || strings.Contains(c, "push") {
		t.Errorf("cancel-in-progress = %q, want only for pull requests", c)
	}
	want := map[string]map[string]string{
		"setup":            {"contents": "read"},
		"check":            {"contents": "read"},
		"build":            {"contents": "read"},
		"code-checks":      {"contents": "read"},
		"build-typescript": {"contents": "read"},
		"plan-skipped":     {},
		"plan":             {"id-token": "write", "contents": "read", "pull-requests": "write", "actions": "read"},
		"rdk-checks":       {},
		"apply":            {"id-token": "write", "contents": "read"},
		"apply-production": {"id-token": "write", "contents": "read", "actions": "read"},
		// The tests are the project's own code: they get a token, for their own role, and no more.
		"deploy-tests":            {"id-token": "write", "contents": "read"},
		"deploy-tests-production": {"id-token": "write", "contents": "read"},
		// The same, for getting a token of a test login: the script keeps it from the tests.
		"browser-tests":            {"id-token": "write", "contents": "read"},
		"browser-tests-production": {"id-token": "write", "contents": "read"},
	}
	if len(w.Jobs) != len(want) {
		t.Errorf("jobs = %v", keys(w.Jobs))
	}
	for name, perms := range want {
		if diff := cmp.Diff(perms, w.Jobs[name].Permissions); diff != "" {
			t.Errorf("%s permissions (-want +got):\n%s", name, diff)
		}
	}
}

func TestWorkflowJobGraph(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	for name, want := range map[string][]string{
		"setup": nil, "check": {"setup"}, "build": {"setup"}, "code-checks": {"setup"}, "build-typescript": {"setup"},
		"plan": {"build", "build-typescript", "check", "setup"}, "apply": {"build", "build-typescript", "check", "code-checks", "setup"},
		"apply-production": {"apply", "browser-tests", "build", "build-typescript", "check", "code-checks", "deploy-tests", "setup"},
		"deploy-tests":     {"apply", "setup"}, "deploy-tests-production": {"apply-production", "setup"},
		"browser-tests": {"apply", "setup"}, "browser-tests-production": {"apply-production", "setup"},
		"rdk-checks": {"build", "build-typescript", "check", "code-checks", "plan", "setup"},
	} {
		if got := needs(w.Jobs[name]); !slices.Equal(got, want) {
			t.Errorf("%s needs %v, want %v", name, got, want)
		}
	}
	// Plans need AWS credentials: a fork's pull requests, and runs that Dependabot
	// starts, get none.
	wantIf := func(name, want string) {
		t.Helper()
		if got := strings.Join(strings.Fields(w.Jobs[name].If), " "); got != want {
			t.Errorf("%s: if = %q, want %q", name, got, want)
		}
	}
	// With no code checks, or no TypeScript, their job is skipped, which would skip the plans and
	// applies too, so each says what it needs. TestNothingIsDeployedUnlessEveryJobBeforePassed
	// and TestTheBuildOfTypeScript play it out.
	const built = "needs.setup.result == 'success' && needs.check.result == 'success' && needs.build.result == 'success' && " +
		"(needs.build-typescript.result == 'success' || (needs.build-typescript.result == 'skipped' && needs.setup.outputs.typescript == '[]')) && "
	const passed = built + "(needs.code-checks.result == 'success' || (needs.code-checks.result == 'skipped' && needs.setup.outputs.checks == '[]'))"
	wantIf("build-typescript", "needs.setup.outputs.typescript != '[]'")
	wantIf("plan", "!cancelled() && github.event_name == 'pull_request' && needs.setup.outputs.all != '[]' && "+built+
		"github.event.pull_request.head.repo.full_name == github.repository && "+
		"github.actor != 'dependabot[bot]'")
	wantIf("plan-skipped", "github.event_name == 'pull_request' && "+
		"(github.event.pull_request.head.repo.full_name != github.repository || "+
		"github.actor == 'dependabot[bot]')")
	// Always: a required job that is skipped counts as passed.
	wantIf("rdk-checks", "always() && github.event_name == 'pull_request'")
	wantIf("code-checks", "needs.setup.outputs.checks != '[]'")
	wantIf("apply", "!cancelled() && github.ref == 'refs/heads/main' && needs.setup.outputs.first_wave != '[]' && "+passed)
	// Production runs when the first wave was skipped for being empty, not
	// when it failed, and never when check or build did not succeed.
	wantIf("apply-production", "!cancelled() && github.ref == 'refs/heads/main' && needs.setup.outputs.production != '[]' && "+
		passed+" && (needs.apply.result == 'success' || needs.apply.result == 'skipped') && "+
		"(needs.deploy-tests.result == 'success' || (inputs.bypass && needs.deploy-tests.result != 'skipped') || (needs.deploy-tests.result == 'skipped' && "+
		"(needs.setup.outputs.deploy_tests == '[]' || needs.setup.outputs.first_wave == '[]'))) && "+
		"(needs.browser-tests.result == 'success' || (inputs.bypass && needs.browser-tests.result != 'skipped') || (needs.browser-tests.result == 'skipped' && "+
		"(needs.setup.outputs.browser_tests == '[]' || needs.setup.outputs.first_wave == '[]')))")
	for name, of := range map[string][3]string{"deploy-tests": {"first_wave", "apply", "deploy_tests"}, "deploy-tests-production": {"production", "apply-production", "deploy_tests"},
		"browser-tests": {"first_wave", "apply", "browser_tests"}, "browser-tests-production": {"production", "apply-production", "browser_tests"}} {
		wantIf(name, "!cancelled() && github.ref == 'refs/heads/main' && needs.setup.outputs."+of[2]+" != '[]' && needs.setup.outputs."+of[0]+" != '[]' && "+
			"needs.setup.result == 'success' && needs."+of[1]+".result == 'success'")
	}
	// Every job with a matrix has the empty guard.
	for name, j := range w.Jobs {
		if len(j.Strategy.Matrix) > 0 && !strings.Contains(j.If, "!= '[]'") {
			t.Errorf("%s has a matrix and no empty guard", name)
		}
		if len(j.Strategy.Matrix) > 0 && j.Strategy.FailFast {
			t.Errorf("%s fails fast: a failed environment would hide the others' results", name)
		}
	}
}

// A deploy role trusts a job in the GitHub environment of its name, and a tests' role one in
// another, so neither job can have the other's role.
func TestEnvironmentIsOnTheApplyJobsOnly(t *testing.T) {
	t.Parallel()
	for name, j := range parseWorkflow(t).Jobs {
		if strings.HasPrefix(name, "deploy-tests") || strings.HasPrefix(name, "browser-tests") {
			if j.Environment != "rdk-tests-${{ matrix.env }}" {
				t.Errorf("%s environment = %q", name, j.Environment)
			}
			continue
		}
		want := strings.HasPrefix(name, "apply")
		if got := j.Environment == "${{ matrix.env }}"; got != want {
			t.Errorf("%s environment = %q", name, j.Environment)
		}
		if !want && j.Environment != "" {
			t.Errorf("%s names an environment, which would need its approval", name)
		}
	}
}

// main's rules ask for this job alone. It passes only if the others did, or if the plans
// had a reason not to run, or if there are no code checks.
func TestTheRequiredCheckSumsUpTheOthers(t *testing.T) {
	t.Parallel()
	j := parseWorkflow(t).Jobs["rdk-checks"]
	if len(j.Steps) != 1 || j.Steps[0].Uses != "" || strings.Contains(j.Steps[0].Run, "${{") {
		t.Fatalf("steps = %+v", j.Steps)
	}
	if got, want := j.Steps[0].Env["RESULTS"], "${{ needs.setup.result }} ${{ needs.check.result }} ${{ needs.build.result }} ${{ needs.code-checks.result }} ${{ needs.plan.result }}"; got != want {
		t.Fatalf("RESULTS = %q, want %q", got, want)
	}
	if got, want := j.Steps[0].Env["CHECKS"], "${{ needs.setup.outputs.checks }}"; got != want {
		t.Fatalf("CHECKS = %q, want %q", got, want)
	}
	if e := j.Steps[0].Env; e["BUILD_TYPESCRIPT"] != "${{ needs.build-typescript.result }}" || e["TYPESCRIPT"] != "${{ needs.setup.outputs.typescript }}" {
		t.Fatalf("env = %v", e)
	}
	apps, built := "[]", "skipped"
	passes := func(checks string, results ...string) {
		t.Helper()
		all := strings.Join(results, " ")
		cmd := exec.Command("bash", "-e", "-c", j.Steps[0].Run)
		cmd.Env = append(os.Environ(), "RESULTS="+all, "CHECKS="+checks, "TYPESCRIPT="+apps, "BUILD_TYPESCRIPT="+built)
		out, err := cmd.CombinedOutput()
		want := all == "success success success success success" || all == "success success success success skipped" ||
			checks == "[]" && (all == "success success success skipped success" || all == "success success success skipped skipped")
		want = want && (built == "success" || built == "skipped" && apps == "[]")
		if (err == nil) != want {
			t.Errorf("%s, checks %q, build-typescript %s of %q: passed: %v\n%s", all, checks, built, apps, err == nil, out)
		}
	}
	ends := []string{"success", "failure", "cancelled", "skipped"}
	for _, setup := range ends {
		for _, check := range ends {
			for _, build := range ends {
				for _, code := range ends {
					for _, plan := range ends {
						passes(`["go-test"]`, setup, check, build, code, plan)
					}
				}
			}
		}
	}
	for _, checks := range []string{"[]", ""} { // empty when setup failed
		for _, one := range ends {
			for _, plan := range ends {
				passes(checks, one, "success", "success", "skipped", plan)
				passes(checks, "success", one, "success", "skipped", plan)
				passes(checks, "success", "success", one, "skipped", plan)
				passes(checks, "success", "success", "success", one, plan)
			}
		}
	}
	for _, apps = range []string{"[]", `["web"]`, ""} {
		for _, built = range ends {
			for _, plan := range ends {
				passes(`["go-test"]`, "success", "success", "success", "success", plan)
				passes("[]", "success", "success", "success", "skipped", plan)
				passes("[]", "success", "success", "failure", "skipped", plan)
			}
		}
	}
}

func TestEveryJobChecksOutThenUsesOneLocalAction(t *testing.T) {
	t.Parallel()
	for name, j := range parseWorkflow(t).Jobs {
		if name == "plan-skipped" {
			// Prints one notice: nothing to check out, nothing to trust.
			if len(j.Steps) != 1 || j.Steps[0].Uses != "" || !strings.Contains(j.Steps[0].Run, "::notice::plans are skipped for pull requests from forks") ||
				len(j.Permissions) != 0 || j.Needs != nil {
				t.Errorf("plan-skipped = %+v", j)
			}
			continue
		}
		if name == "rdk-checks" {
			continue // TestTheRequiredCheckSumsUpTheOthers
		}
		if len(j.Steps) != 2 || !strings.HasPrefix(j.Steps[0].Uses, "actions/checkout@") ||
			j.Steps[0].With["persist-credentials"] != false ||
			!strings.HasPrefix(j.Steps[1].Uses, "./rdk-managed/pipeline/actions/") || j.Steps[1].Run != "" {
			t.Errorf("%s steps = %+v", name, j.Steps)
		}
	}
}

var pinned = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(/[A-Za-z0-9_./-]+)?@[0-9a-f]{40}$`)

// usesLines finds every `uses:` with its comment, in raw text, because a YAML
// parse drops the comment that names the version.
func usesLines(text string) [][2]string {
	var out [][2]string
	re := regexp.MustCompile(`(?m)^\s*(?:- )?uses: (\S+)(.*)$`)
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		out = append(out, [2]string{m[1], m[2]})
	}
	return out
}

func TestRemoteActionsArePinnedToACommit(t *testing.T) {
	t.Parallel()
	texts := map[string]string{"workflow": string(workflow)}
	for p, b := range render(t, sample()).managed {
		if strings.HasSuffix(p, "action.yml") {
			texts[p] = string(b)
		}
	}
	remote := 0
	for name, text := range texts {
		for _, u := range usesLines(text) {
			if strings.HasPrefix(u[0], "./") {
				if _, err := os.Stat(filepath.Join("static", strings.Replace(strings.TrimPrefix(u[0], "./rdk-managed/pipeline/"), "actions/", "actions/", 1), "action.yml")); err != nil && name == "workflow" {
					t.Errorf("%s uses %s, which is not generated: %v", name, u[0], err)
				}
				continue
			}
			remote++
			if !pinned.MatchString(u[0]) {
				t.Errorf("%s: %s is not pinned to a full commit SHA", name, u[0])
			}
			if !regexp.MustCompile(`^\s*# v\d+(\.\d+)*\s*$`).MatchString(u[1]) {
				t.Errorf("%s: %s lacks a version comment (%q)", name, u[0], u[1])
			}
		}
	}
	if remote < 8 {
		t.Errorf("found only %d remote actions; the check is not looking", remote)
	}
}

func TestComposedActions(t *testing.T) {
	t.Parallel()
	r := render(t, sample())
	type action struct {
		Inputs  map[string]any `yaml:"inputs"`
		Outputs map[string]any `yaml:"outputs"`
		Runs    struct {
			Using string `yaml:"using"`
			Steps []step `yaml:"steps"`
		} `yaml:"runs"`
	}
	load := func(name string) action {
		var a action
		if err := yaml.Unmarshal(r.managed["pipeline/actions/"+name+"/action.yml"], &a); err != nil {
			t.Fatal(err)
		}
		if a.Runs.Using != "composite" {
			t.Errorf("%s is %q, want composite", name, a.Runs.Using)
		}
		for _, s := range a.Runs.Steps {
			if s.Run != "" && s.Shell != "bash" {
				t.Errorf("%s: a run step without shell: bash", name)
			}
			// Scripts, never inline logic, and never an expression spliced
			// into a shell command.
			if strings.Contains(s.Run, "${{") {
				t.Errorf("%s: expression in run: %s", name, s.Run)
			}
		}
		return a
	}
	for _, name := range []string{"plan", "apply", "bootstrap-check"} {
		if _, ok := load(name).Inputs["environment"]; !ok {
			t.Errorf("%s has no environment input", name)
		}
	}
	// The check fails an apply for what only warns in a plan, so each says
	// which it is.
	if _, ok := load("bootstrap-check").Inputs["job"]; !ok {
		t.Error("bootstrap-check has no job input")
	}
	for _, name := range []string{"plan", "apply"} {
		for _, s := range load(name).Runs.Steps {
			if strings.Contains(s.Uses, "bootstrap-check") && s.With["job"] != name {
				t.Errorf("%s runs the bootstrap check with %v", name, s.With)
			}
		}
	}
	// Both credential-taking actions assume, report failure, then check the
	// bootstrap, before any hook or Terraform.
	order := func(name string, want []string) {
		t.Helper()
		var got []string
		for _, s := range load(name).Runs.Steps {
			for _, w := range slices.Compact(slices.Sorted(slices.Values(want))) {
				if strings.Contains(s.Uses, w) || strings.Contains(s.Run, w) {
					got = append(got, w)
				}
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s steps in order %v, want %v", name, got, want)
		}
	}
	order("plan", []string{"check-reviewers.sh", "configure-aws-credentials", "assume-failed.sh", "bootstrap-check", "install-terraform.sh", "pre-plan", "plan.sh", "plan-comment.sh"})
	order("apply", []string{"check-reviewers.sh", "configure-aws-credentials", "assume-failed.sh", "bootstrap-check", "install-terraform.sh", "pre-apply", "apply.sh", "configure-aws-credentials", "upload-artifact", "upload-artifact", "post-apply"})
	order("deploy-tests", []string{"setup-go", "download-artifact", "deploy-tests.sh"})
	order("browser-tests", []string{"download-artifact", "browser-login/go.mod", "setup-go", "browser-tests.sh"})
	order("build", []string{"pre-build", "build.sh", "post-build", "upload-artifact"})
	// The role comes from environments.json, through the env step.
	for name, field := range map[string]string{"plan": "plan_role_arn", "apply": "apply_role_arn"} {
		var creds step
		for _, s := range load(name).Runs.Steps {
			if strings.Contains(s.Uses, "configure-aws-credentials") {
				creds = s
			}
		}
		if !creds.ContinueOnError {
			t.Errorf("%s: the credentials step must continue-on-error, so the failure can be explained", name)
		}
		if creds.With["role-to-assume"] != "${{ steps.env.outputs."+field+" }}" {
			t.Errorf("%s assumes %v", name, creds.With["role-to-assume"])
		}
	}
	// A failed plan updates its comment, after everything else, without
	// failing a step of its own. Only what fails the job for production's reviewers comes later,
	// as the comment is then right.
	plan := load("plan").Runs.Steps
	failed, last := plan[len(plan)-2], plan[len(plan)-1]
	if !strings.Contains(failed.Run, "plan-failed.sh") || failed.If != "failure()" || !failed.ContinueOnError {
		t.Errorf("plan's last step but one = %+v", failed)
	}
	if !strings.Contains(last.Run, "exit 1") || last.If != "steps.reviewers.outputs.failed == 'true'" || last.ContinueOnError {
		t.Errorf("plan's last step = %+v", last)
	}
	// The reviewer check is for production only and comes first.
	apply := load("apply").Runs.Steps
	for name, second := range map[string]step{"apply": apply[1], "plan": plan[1]} {
		if !strings.HasSuffix(second.Run, `check-reviewers.sh" "$RDK_ENVIRONMENT_NAME" `+name) || second.If != "steps.env.outputs.type != 'dev' && steps.env.outputs.type != 'stage'" || second.ContinueOnError {
			t.Errorf("the second step of %s = %+v", name, second)
		}
	}
	for _, o := range []string{"all", "first_wave", "production", "deploy_tests", "browser_tests", "checks"} {
		if _, ok := load("setup").Outputs[o]; !ok {
			t.Errorf("setup has no %s output", o)
		}
		if want := "${{ steps.matrices.outputs." + o + " }}"; parseWorkflow(t).Jobs["setup"].Outputs[o] != want {
			t.Errorf("the setup job does not pass %s on", o)
		}
	}
	// What the tests get is one file, which only a project that has tests saves.
	saved := 0
	for _, s := range apply {
		if !strings.Contains(s.Uses, "upload-artifact") {
			continue
		}
		saved++
		if !slices.ContainsFunc([]string{"deploy", "browser"}, func(of string) bool {
			return s.If == "steps.apply.outputs."+of+"_tests != ''" && s.With["path"] == "${{ steps.apply.outputs."+of+"_tests }}" && s.With["name"] == "rdk-"+of+"-tests-${{ inputs.environment }}"
		}) {
			t.Errorf("apply saves %+v", s)
		}
	}
	if saved != 2 {
		t.Errorf("apply saves %d files, want 2", saved)
	}
}

func TestActionlintAndShellcheck(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	render(t, sample()).writeTo(t, dir)
	if path, err := exec.LookPath("actionlint"); err != nil {
		t.Log("actionlint is not installed; CI installs it")
	} else {
		// actionlint finds the project by its .git directory.
		if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(path, "-no-color")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("actionlint: %v\n%s", err, out)
		}
	}
	sc, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Log("shellcheck is not installed; CI installs it")
		return
	}
	files, _ := filepath.Glob(filepath.Join(dir, "rdk-managed", "pipeline", "*.sh"))
	checks, _ := filepath.Glob(filepath.Join(dir, "rdk-managed", "pipeline", "checks", "*.sh"))
	if len(checks) != len(codecheck.All()) {
		t.Fatalf("found %d scripts of checks, want %d", len(checks), len(codecheck.All()))
	}
	files = append(files, checks...)
	if len(files) < 10 {
		t.Fatalf("found %d scripts", len(files))
	}
	cmd := exec.Command(sc, append([]string{"-x", "-P", "SCRIPTDIR", "-s", "bash"}, files...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("shellcheck: %v\n%s", err, out)
	}
}

// The check job's notice for other repositories' deployments compares a pull
// request's merge commit with its base, so the job checks out two commits and
// adds no permission; the check action runs the script before the drift check.
func TestCheckJobNoticesNeedHistoryAndNoNewPermission(t *testing.T) {
	t.Parallel()
	j := parseWorkflow(t).Jobs["check"]
	if len(j.Steps) != 2 || j.Steps[0].With["fetch-depth"] != uint64(2) {
		t.Errorf("check job steps = %+v, want a checkout with fetch-depth 2 and the action", j.Steps)
	}
	if !slices.Equal(keys(j.Permissions), []string{"contents"}) || j.Permissions["contents"] != "read" {
		t.Errorf("check job permissions = %v, want contents: read only", j.Permissions)
	}
	var action struct {
		Runs struct {
			Steps []step `yaml:"steps"`
		} `yaml:"runs"`
	}
	raw, err := static.ReadFile("static/actions/check/action.yml")
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &action); err != nil {
		t.Fatal(err)
	}
	var runs []string
	for _, s := range action.Runs.Steps {
		runs = append(runs, s.Run)
	}
	if len(runs) != 4 || !strings.Contains(runs[0], "deployment-notice.sh") || !strings.Contains(runs[1], "dependabot.sh") || !strings.Contains(runs[3], "check.sh") {
		t.Errorf("check action runs = %q, want the notice, then Dependabot's run, then setup-go, then check.sh", runs)
	}
}
