package main

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// Both stores return ReadDir sorted by name, so parse always yields
// definitions in file-name order (DD-1) and the rest of the pipeline is only
// ever run on that order. Everything after parse must not depend on it: these
// tests run Resolve and Build over shuffled definitions and require the same
// result. They guard against order creeping in through map iteration, a loop
// over defs that skips a sort, or a consumer being handled before its target.

const (
	shuffleIterations  = 50
	shuffleSeedEnv     = "RDK_SHUFFLE_SEED"
	defaultShuffleSeed = 20261222
)

// shuffleSeed is the seed for this run: RDK_SHUFFLE_SEED if set, else a fixed
// default so CI is deterministic. It is logged so a failure can be repeated
// with RDK_SHUFFLE_SEED=<seed> go test -run Order .
func shuffleSeed(t *testing.T) uint64 {
	t.Helper()
	seed := uint64(defaultShuffleSeed)
	if s := os.Getenv(shuffleSeedEnv); s != "" {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			t.Fatalf("%s=%q is not an unsigned integer: %v", shuffleSeedEnv, s, err)
		}
		seed = v
	}
	t.Logf("shuffle seed %d (reproduce with %s=%d)", seed, shuffleSeedEnv, seed)
	return seed
}

// connectNames is what apply gives the resolver.
func connectNames(defs []parse.Definition, table naming.Table) connect.Names {
	var envs []string
	for _, d := range defs {
		if d.Kind == "environment" {
			envs = append(envs, d.Name)
		}
	}
	slices.Sort(envs)
	return connect.Names{Table: table, Environments: envs}
}

func lambdaYAML(name string, conns string) string {
	y := fmt.Sprintf("kind: lambda\nname: %s\ndescription: Test lambda %s\ninput: { type: %sIn }\noutput: { type: %sOut }\n",
		name, name, camel(name), camel(name))
	if conns != "" {
		y += "connections:\n" + conns
	}
	return y
}

const rawInvokes = "outputs:\n  rule_arn: { description: The rule }\n" +
	"connections:\n  ingest: [{ profile: invoke, service: events.amazonaws.com, source: rule_arn }]\n  photos: [{ profile: read-only }]\n"

func rawYAML(name, rest string) string {
	return fmt.Sprintf("kind: terraform\nname: %s\ndescription: Test module %s\n", name, name) + rest
}

func camel(s string) string {
	var b strings.Builder
	for _, p := range strings.Split(s, "-") {
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	return b.String()
}

func bucketYAML(name string) string {
	return fmt.Sprintf("kind: s3-bucket\nname: %s\ndescription: Test bucket %s\n", name, name)
}

// parseSet writes files (name -> YAML) into a Mem store and parses them.
func parseSet(t *testing.T, files map[string]string) []parse.Definition {
	t.Helper()
	mem := repofs.NewMem()
	for name, y := range files {
		if err := mem.Seed(path.Join(apply.DefsDir, name), []byte(y)); err != nil {
			t.Fatal(err)
		}
	}
	defs, _, err := parse.Dir(mem, apply.DefsDir)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return defs
}

// goldenConnections returns the connections golden case's definitions.
func goldenConnections(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for name, y := range readTree(t, filepath.Join("testdata", "golden", "connections", "rdk")) {
		files[name] = y
	}
	return files
}

// outcome is everything Resolve and Build produce, as comparable text.
type outcome struct {
	files       map[string]string // every file Build produces, managed and seeds
	diagnostics []string          // errors then warnings, in Resolve's order
	names       []string          // the naming table, one line per name
	nameDiags   []string          // naming diagnostics, in NameTable's order
	warnings    []string
	buildErr    string
}

func render(d diag.Diagnostic) string {
	return fmt.Sprintf("code=%s file=%s field=%s summary=%q hint=%q attrs=%v", d.Code, d.File, d.Field, d.Summary, d.Hint, d.Attrs)
}

// deploymentsFor is two deployments of the definitions, as two deployment files
// would give: the repository's own (acme-org/demo) and another owner's copy of
// it, each with numbers, regions and reviewers of its own. The environments and
// the account names are the definitions'.
func deploymentsFor(defs []parse.Definition) []deployment.Deployment {
	str := func(m map[string]any, k string) string { v, _ := m[k].(string); return v }
	mk := func(owner, name, prefix string, first int, regions [2]string, reviewer string) deployment.Deployment {
		dep := deployment.Deployment{
			Path: deployment.Path{Host: "github.com", Owner: owner, Name: name}, File: "rdk/deployments/github.com/" + owner + "/" + name + ".yaml",
			RepositoryID: strconv.Itoa(first * 1000), OwnerID: strconv.Itoa(first * 10), StatePrefix: prefix, StateProfile: "standard",
			Accounts: map[string]string{}, Environments: map[string]deployment.DeployedEnvironment{},
		}
		var accounts []string
		for _, d := range defs {
			if d.Kind == "environment" && !slices.Contains(accounts, str(d.Attrs, "account")) {
				accounts = append(accounts, str(d.Attrs, "account"))
			}
		}
		slices.Sort(accounts)
		for i, a := range accounts {
			dep.Accounts[a] = strings.Repeat(strconv.Itoa(first+i), 12)
		}
		for _, d := range defs {
			if d.Kind != "environment" {
				continue
			}
			region, reviewers := regions[0], []string{}
			if str(d.Attrs, "type") == "prod" {
				region, reviewers = regions[1], []string{reviewer}
			}
			dep.Environments[d.Name] = deployment.DeployedEnvironment{
				AccountName: str(d.Attrs, "account"), Account: dep.Accounts[str(d.Attrs, "account")], Region: region, Reviewers: reviewers, File: dep.File,
			}
		}
		return dep
	}
	return []deployment.Deployment{
		mk("acme-org", "demo", "rdk-terraform-state", 1, [2]string{"ap-southeast-2", "us-east-1"}, "acme-org/platform"),
		mk("someone", "demo", "someone-state", 3, [2]string{"eu-west-1", "eu-west-2"}, "someone-else"),
	}
}

func runWith(t *testing.T, defs []parse.Definition, deps []deployment.Deployment, build bool) outcome {
	t.Helper()
	var o outcome
	table, nds := apply.NameTable(defs, naming.Default{})
	for _, d := range nds {
		o.nameDiags = append(o.nameDiags, render(d))
	}
	for _, e := range table.Environments() {
		for _, r := range table.Resources(e) {
			for _, it := range table.Names(e, r) {
				o.names = append(o.names, fmt.Sprintf("%s/%s/%s (%s) = %s", e, r, it.Input, it.Label, it.Name))
			}
		}
	}
	graph, ds := connect.Resolve(defs, connectNames(defs, table))
	for _, d := range ds {
		o.diagnostics = append(o.diagnostics, render(d))
	}
	_, warns := connect.Split(ds)
	for _, w := range warns {
		o.warnings = append(o.warnings, render(w))
	}
	if !build {
		return o
	}
	set, err := generate.Build(defs, deps, graph, table, generate.Context{ModulePath: "example.com/golden"})
	if err != nil {
		o.buildErr = err.Error()
		return o
	}
	// Materialising into a Mem store exposes the managed files and the seeds
	// alike, as bytes.
	mem := repofs.NewMem()
	set.AllowOutside(".github/workflows/rdk.yml", ".github/workflows/rdk-security.yml") // the pipeline's, outside the managed dir
	if err := mem.Materialize(apply.ManagedDir, set); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	o.files = map[string]string{}
	for p, b := range mem.Files() {
		o.files[p] = string(b)
	}
	return o
}

// firstDifference describes where two outcomes first differ, or "" if equal.
func firstDifference(want, got outcome) string {
	if want.buildErr != got.buildErr {
		return fmt.Sprintf("build error differs:\n want %q\n  got %q", want.buildErr, got.buildErr)
	}
	for _, p := range slices.Sorted(mapKeys(want.files, got.files)) {
		w, wok := want.files[p]
		g, gok := got.files[p]
		if wok != gok || w != g {
			return fmt.Sprintf("file %s differs (present want=%v got=%v, %d vs %d bytes)\n--- want\n%s\n--- got\n%s", p, wok, gok, len(w), len(g), w, g)
		}
	}
	for _, c := range []struct {
		what      string
		want, got []string
	}{{"diagnostics", want.diagnostics, got.diagnostics}, {"warnings", want.warnings, got.warnings},
		{"names", want.names, got.names}, {"naming diagnostics", want.nameDiags, got.nameDiags}} {
		if len(c.want) != len(c.got) {
			return fmt.Sprintf("%s: %d want, %d got\n want %q\n  got %q", c.what, len(c.want), len(c.got), c.want, c.got)
		}
		for i := range c.want {
			if c.want[i] != c.got[i] {
				return fmt.Sprintf("%s[%d] differs:\n want %s\n  got %s", c.what, i, c.want[i], c.got[i])
			}
		}
	}
	return ""
}

func mapKeys(a, b map[string]string) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		seen := map[string]bool{}
		for _, m := range []map[string]string{a, b} {
			for k := range m {
				if !seen[k] {
					seen[k] = true
					if !yield(k) {
						return
					}
				}
			}
		}
	}
}

// assertOrderIndependent computes the baseline in parse's order, then repeats
// it over the reversed definitions and shuffleIterations seeded shuffles.
func assertOrderIndependent(t *testing.T, defs []parse.Definition, build bool) outcome {
	t.Helper()
	seed := shuffleSeed(t)
	baseDeps := deploymentsFor(defs)
	want := runWith(t, defs, baseDeps, build)
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	for i := 0; i <= shuffleIterations; i++ {
		shuffled := slices.Clone(defs)
		if i == 0 {
			slices.Reverse(shuffled)
		} else {
			rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		}
		// The deployments too: their order must not matter either.
		deps := slices.Clone(baseDeps)
		if i == 0 {
			slices.Reverse(deps)
		} else {
			rng.Shuffle(len(deps), func(a, b int) { deps[a], deps[b] = deps[b], deps[a] })
		}
		order := make([]string, len(shuffled))
		for j, d := range shuffled {
			order[j] = d.File
		}
		if diff := firstDifference(want, runWith(t, shuffled, deps, build)); diff != "" {
			t.Fatalf("result depends on definition order (seed %d, iteration %d, order %v):\n%s", seed, i, order, diff)
		}
	}
	return want
}

func TestResolveAndBuildDoNotDependOnDefinitionOrder(t *testing.T) {
	files := goldenConnections(t)
	files["aaa-first.yaml"] = lambdaYAML("aaa-first", "  zzz-bucket: [{ profile: write-only }]\n  archive: [{}]\n")
	files["zzz-bucket.yaml"] = bucketYAML("zzz-bucket")
	files["ingest.yaml"] = lambdaYAML("ingest", "  photos: [{ profile: write-only }]\n  uploads: [{}]\n")
	files["reporter.yaml"] = lambdaYAML("reporter", "  archive: [{ profile: read-only }]\n  uploads: [{ profile: read-only }]\n")
	files["uploads.yaml"] = bucketYAML("uploads")
	files["config.yaml"] = "kind: config\nname: demo\n"
	files["dev.yaml"] = envYAML("dev", "dev", "workloads-dev")
	files["stage.yaml"] = envYAML("stage", "stage", "workloads-dev")
	// A third environment in another account, so bootstrap has two
	// directories, and each deployment two regions, to keep in order.
	files["prod.yaml"] = envYAML("prod", "prod", "workloads-prod")
	// Two modules of the user's that use each other's outputs, both starting one
	// function.
	files["raw-a.yaml"] = rawYAML("raw-a", "inputs:\n  other: { ref: raw-b.rule_arn }\n  bucket: { ref: uploads.name }\n  days: { value: 14 }\n"+rawInvokes)
	files["raw-b.yaml"] = rawYAML("raw-b", "inputs:\n  other: { ref: raw-a.rule_arn }\n"+rawInvokes)
	// What a bucket keeps is from two policies, one of which names what the other has.
	files["logs.yaml"] = bucketYAML("logs") + "retention_policy: week\nfolders:\n  b/c: { retention_policy: day }\n  b: { retention_policy: day }\n  a: { retention_policy: day }\n"
	files["keeps.yaml"] = "kind: policy/s3-bucket\nname: keeps\ndescription: d\nretention:\n  week: { remove_after_days: { default: 7, prod: 8 } }\n  day: { remove_after_days: { default: 1 } }\n"
	files["also.yaml"] = "kind: policy/s3-bucket\nname: also\ndescription: d\nstorage:\n  archive: { class: { default: glacier-instant } }\ndefaults:\n  retention: { prod: week }\n  storage: { stage: archive }\n"
	defs := parseSet(t, files)

	want := assertOrderIndependent(t, defs, true)
	if vars := want.files["rdk-managed/terraform/environments/prod.tfvars.json"]; !strings.Contains(vars, `"retention.remove_after_days": 8`) || !strings.Contains(vars, `"storage.class": "intelligent-tiering"`) {
		t.Errorf("what the policies say of buckets is not in the result:\n%s", vars)
	}
	if main := want.files["rdk-managed/terraform/main.tf.json"]; !strings.Contains(main, "rdk_invoke_raw-a_ingest") || !strings.Contains(main, "rdk_invoke_raw-b_ingest") || want.files["terraform/raw-a/main.tf"] == "" {
		t.Error("the modules of the user's are not in the result")
	}
	// Two environments, and names asked for in both.
	if len(want.names) == 0 || len(want.nameDiags) != 0 {
		t.Fatalf("names %d, naming diagnostics %q", len(want.names), want.nameDiags)
	}

	// The shuffle compares every generated file, so the variables files are
	// covered; check they exist and hold names.
	for _, env := range []string{"dev", "stage"} {
		f := want.files["rdk-managed/terraform/environments/"+env+".tfvars.json"]
		if !strings.Contains(f, `"zzz-bucket"`) || !strings.Contains(f, `"log_group_name"`) {
			t.Errorf("the %s variables file is missing or lacks names:\n%s", env, f)
		}
	}

	// Bootstrap is built from the same shuffled definitions; the comparison
	// above covers every file, so check that it is really there.
	for _, f := range []string{
		"workloads-dev/account.yaml", "workloads-dev/roles.yaml", "workloads-dev/alarms.yaml", "workloads-dev/bootstrap.sh", "workloads-dev/README.md",
		"workloads-prod/bootstrap.sh", "workloads-prod/README.md",
	} {
		if _, ok := want.files["rdk-managed/bootstrap/"+f]; !ok {
			t.Errorf("no bootstrap file %s", f)
		}
	}
	// Each deployment's JSON is generated from the shuffled definitions too
	// (the comparison above covers its bytes): check both are there, with all
	// three environments and both accounts, each with its own numbers and
	// regions.
	for path, ws := range map[string][]string{
		"rdk-managed/deployments/github.com/acme-org/demo.json": {`"dev": {`, `"stage": {`, `"prod": {`, `"workloads-dev": "111111111111"`, `"workloads-prod": "222222222222"`, `"us-east-1": {`, `"acme-org/platform"`},
		"rdk-managed/deployments/github.com/someone/demo.json":  {`"dev": {`, `"stage": {`, `"prod": {`, `"workloads-dev": "333333333333"`, `"workloads-prod": "444444444444"`, `"eu-west-2": {`, `"someone-else"`, `someone-state`},
	} {
		dj := want.files[path]
		for _, w := range ws {
			if !strings.Contains(dj, w) {
				t.Errorf("%s lacks %s:\n%s", path, w, dj)
			}
		}
	}
	if !strings.Contains(want.files["rdk-managed/bootstrap/workloads-dev/bootstrap.sh"], "ROLES=(\n  'dev demo-dev-rdk-bootstrap'\n  'stage demo-stage-rdk-bootstrap'\n)\n") {
		t.Error("the script does not list dev then stage")
	}
	for p := range want.files {
		if strings.Contains(p, "/bootstrap/") && strings.Contains(p, "/parameters/") {
			t.Errorf("a parameters file, %s: the parameters are in the deployment's JSON", p)
		}
	}

	// The set must really exercise what it claims to: if these stop holding
	// the shuffle proves less than it appears to.
	if len(want.diagnostics) != 0 {
		t.Fatalf("the success set has diagnostics: %q", want.diagnostics)
	}
	table, _ := apply.NameTable(defs, naming.Default{})
	graph, _ := connect.Resolve(defs, connectNames(defs, table))
	archive, _ := graph.Node("archive")
	if len(archive.In) != 3 { // thumbnailer, aaa-first, reporter
		t.Errorf("archive is connected from %d consumers, want 3", len(archive.In))
	}
	if first, _ := graph.Node("aaa-first"); len(first.Out) != 2 {
		t.Errorf("aaa-first connects to %d targets, want 2", len(first.Out))
	}
	if !strings.Contains(want.files["rdk-managed/README.md"], "### aaa-first (lambda)") {
		t.Error("the README does not describe aaa-first")
	}
}

func TestConnectionErrorsDoNotDependOnDefinitionOrder(t *testing.T) {
	files := map[string]string{
		"config.yaml":       "kind: config\nname: demo\n",
		"photos.yaml":       bucketYAML("photos"),
		"aws-lambda-x.yaml": bucketYAML("aws-lambda-x"), // its key is reserved by Lambda
		"target-fn.yaml":    lambdaYAML("target-fn", ""),
		"a-unknown.yaml":    lambdaYAML("a-unknown", "  phtos: [{}]\n  nowhere-at-all: [{}]\n"),
		"b-nooffer.yaml":    lambdaYAML("b-nooffer", "  dev: [{}]\n  target-fn: [{}]\n"),
		"c-badsetting.yaml": lambdaYAML("c-badsetting", "  photos: [{ profile: sideways }]\n"),
		"d-badkey.yaml":     lambdaYAML("d-badkey", "  aws-lambda-x: [{}]\n"),
		"e-mixed.yaml":      lambdaYAML("e-mixed", "  photos: [{ profile: nonsense }]\n  aws-lambda-x: [{}]\n  gone: [{}]\n"),
		"z-fine.yaml":       lambdaYAML("z-fine", "  photos: [{}]\n"),
		"dev.yaml":          envYAML("dev", "dev", "workloads-dev"),
		"raw-bad.yaml": rawYAML("raw-bad", "inputs:\n  a: { ref: gone.x }\n  b: { ref: raw-bad.x }\n  c: { ref: photos.url }\n  photos: { value: 1 }\n"+
			"connections:\n  photos: [{}]\n  target-fn: [{ profile: invoke, service: events.amazonaws.com, source: rule_arn }]\n"),
	}
	defs := parseSet(t, files)
	want := assertOrderIndependent(t, defs, false)

	joined := strings.Join(want.diagnostics, "\n")
	for _, code := range []string{diag.CodeConnectionTargetUnknown, diag.CodeConnectionTargetNoOffer, diag.CodeConnectionBadKey, diag.CodeConnectionCapabilityMissing,
		diag.CodeReferenceResourceUnknown, diag.CodeReferenceSelf, diag.CodeReferenceOutputUnknown, diag.CodeInputNameClash} {
		if !strings.Contains(joined, "code="+code) {
			t.Errorf("the error set produces no %s diagnostic:\n%s", code, joined)
		}
	}
	if len(want.diagnostics) < 13 {
		t.Errorf("only %d diagnostics, want at least 13:\n%s", len(want.diagnostics), joined)
	}
}

func envYAML(name, typ, account string) string {
	return fmt.Sprintf("kind: environment\nname: %s\ndescription: %s\ntype: %s\naccount: %s\n", name, name, typ, account)
}

func TestNamingErrorsDoNotDependOnDefinitionOrder(t *testing.T) {
	files := map[string]string{
		"config.yaml":  "kind: config\nname: demo\n",
		"dev.yaml":     envYAML("dev", "dev", "workloads-dev"),
		"dev-eu.yaml":  envYAML("dev-eu", "dev", "workloads-dev"),
		"sandbox.yaml": envYAML("sandbox", "dev", "workloads-dev"),
		// dev + eu-photos and dev-eu + photos are both demo-dev-eu-photos-<account>.
		"eu-photos.yaml": bucketYAML("eu-photos"),
		"photos.yaml":    bucketYAML("photos"),
		// 40 characters: fits in dev (62) and not in sandbox (66) or dev-eu (65).
		"long.yaml": bucketYAML(strings.Repeat("x", 40)),
		"fine.yaml": lambdaYAML("fine", ""),
		// Its execution role, demo-dev-rdk-plan, is rdk's own plan role.
		"rdk-plan.yaml": lambdaYAML("rdk-plan", ""),
		"other.yaml":    bucketYAML("other"),
	}
	defs := parseSet(t, files)
	want := assertOrderIndependent(t, defs, false)
	joined := strings.Join(want.nameDiags, "\n")
	for _, code := range []string{diag.CodeNameClash, diag.CodeNameNotPossible} {
		if !strings.Contains(joined, "code="+code) {
			t.Errorf("the error set produces no %s diagnostic:\n%s", code, joined)
		}
	}
	if !strings.Contains(joined, "the plan role that rdk deploys with") {
		t.Errorf("a clash with rdk's own role is not reported:\n%s", joined)
	}
	if len(want.nameDiags) < 4 {
		t.Errorf("only %d naming diagnostics, want at least 3:\n%s", len(want.nameDiags), joined)
	}
}
