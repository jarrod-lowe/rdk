package main

import (
	"cmp"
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

// deploymentsOf is the one deployment today's config and environment fields
// describe, as apply's temporary adapter builds it (which this package cannot
// call): each account number stands as its own account name. Task 9 of the
// deployment-data plan replaces it with real deployment files.
func deploymentsOf(defs []parse.Definition) []deployment.Deployment {
	str := func(m map[string]any, k string) string { v, _ := m[k].(string); return v }
	var dep *deployment.Deployment
	for _, d := range defs {
		if d.Kind != "config" {
			continue
		}
		owner, name, _ := strings.Cut(str(d.Attrs, "repository"), "/")
		prefix, profile := "rdk-terraform-state", "standard"
		if st, ok := d.Attrs["state"].(map[string]any); ok {
			prefix = cmp.Or(str(st, "prefix"), prefix)
			profile = cmp.Or(str(st, "profile"), profile)
		}
		dep = &deployment.Deployment{
			Path: deployment.Path{Host: "github.com", Owner: owner, Name: name}, File: "rdk/" + d.File,
			RepositoryID: str(d.Attrs, "repository_id"), OwnerID: str(d.Attrs, "repository_owner_id"),
			StatePrefix: prefix, StateProfile: profile,
			Accounts: map[string]string{}, Environments: map[string]deployment.DeployedEnvironment{},
		}
	}
	if dep == nil {
		return nil
	}
	for _, d := range defs {
		if d.Kind != "environment" {
			continue
		}
		acct := str(d.Attrs, "account")
		reviewers, _ := d.Attrs["reviewers"].([]string)
		dep.Accounts[acct] = acct
		dep.Environments[d.Name] = deployment.DeployedEnvironment{AccountName: acct, Account: acct, Region: str(d.Attrs, "region"), Reviewers: reviewers, File: "rdk/" + d.File}
	}
	return []deployment.Deployment{*dep}
}

func run(t *testing.T, defs []parse.Definition, build bool) outcome {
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
	set, err := generate.Build(defs, deploymentsOf(defs), graph, table, generate.Context{ModulePath: "example.com/golden"})
	if err != nil {
		o.buildErr = err.Error()
		return o
	}
	// Materialising into a Mem store exposes the managed files and the seeds
	// alike, as bytes.
	mem := repofs.NewMem()
	set.AllowOutside(".github/workflows/rdk.yml") // the pipeline's workflow, outside the managed dir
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
	want := run(t, defs, build)
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	for i := 0; i <= shuffleIterations; i++ {
		shuffled := slices.Clone(defs)
		if i == 0 {
			slices.Reverse(shuffled)
		} else {
			rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		}
		order := make([]string, len(shuffled))
		for j, d := range shuffled {
			order[j] = d.File
		}
		if diff := firstDifference(want, run(t, shuffled, build)); diff != "" {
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
	// Environments need a repository: the roles' trust policies name it.
	files["config.yaml"] = "kind: config\nname: demo\nrepository: acme-org/demo\nrepository_id: \"1508062318\"\nrepository_owner_id: \"41766555\"\n"
	files["dev.yaml"] = envYAML("dev", "development", "123456789012")
	files["stage.yaml"] = envYAML("stage", "stage", "123456789012")
	// A third environment in another account and region, so bootstrap has
	// two directories, and two regions' parameters, to keep in order.
	files["prod.yaml"] = "kind: environment\nname: prod\ndescription: prod\ntype: production\naccount: \"210987654321\"\nregion: us-east-1\nreviewers: [acme-org/platform]\n"
	defs := parseSet(t, files)

	want := assertOrderIndependent(t, defs, true)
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
		"123456789012/account.yaml", "123456789012/roles.yaml", "123456789012/bootstrap.sh", "123456789012/README.md",
		"123456789012/parameters/account-ap-southeast-2.json", "123456789012/parameters/roles-dev.json", "123456789012/parameters/roles-stage.json",
		"210987654321/bootstrap.sh", "210987654321/parameters/roles-prod.json", "210987654321/parameters/account-us-east-1-oidc.json",
	} {
		if _, ok := want.files["rdk-managed/bootstrap/"+f]; !ok {
			t.Errorf("no bootstrap file %s", f)
		}
	}
	// The deployment's JSON is generated from the shuffled definitions too (the
	// comparison above covers its bytes): check it is there, with all three
	// environments and both accounts.
	dj := want.files["rdk-managed/deployments/github.com/acme-org/demo.json"]
	for _, w := range []string{`"dev": {`, `"stage": {`, `"prod": {`, `"123456789012": "123456789012"`, `"210987654321": "210987654321"`, `"us-east-1": {`} {
		if !strings.Contains(dj, w) {
			t.Errorf("the deployment JSON lacks %s:\n%s", w, dj)
		}
	}
	if !strings.Contains(want.files["rdk-managed/bootstrap/123456789012/bootstrap.sh"], "roles_stack ap-southeast-2 dev demo-dev-rdk-bootstrap\nroles_stack ap-southeast-2 stage demo-stage-rdk-bootstrap\n") {
		t.Error("the script does not deploy dev then stage")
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
		"b-nooffer.yaml":    lambdaYAML("b-nooffer", "  target-fn: [{}]\n"),
		"c-badsetting.yaml": lambdaYAML("c-badsetting", "  photos: [{ profile: sideways }]\n"),
		"d-badkey.yaml":     lambdaYAML("d-badkey", "  aws-lambda-x: [{}]\n"),
		"e-mixed.yaml":      lambdaYAML("e-mixed", "  photos: [{ profile: nonsense }]\n  aws-lambda-x: [{}]\n  gone: [{}]\n"),
		"z-fine.yaml":       lambdaYAML("z-fine", "  photos: [{}]\n"),
	}
	defs := parseSet(t, files)
	want := assertOrderIndependent(t, defs, false)

	joined := strings.Join(want.diagnostics, "\n")
	for _, code := range []string{diag.CodeConnectionTargetUnknown, diag.CodeConnectionTargetNoOffer, diag.CodeConnectionBadKey} {
		if !strings.Contains(joined, "code="+code) {
			t.Errorf("the error set produces no %s diagnostic:\n%s", code, joined)
		}
	}
	if len(want.diagnostics) < 7 {
		t.Errorf("only %d diagnostics, want at least 7:\n%s", len(want.diagnostics), joined)
	}
}

func envYAML(name, typ, account string) string {
	return fmt.Sprintf("kind: environment\nname: %s\ndescription: %s\ntype: %s\naccount: \"%s\"\nregion: ap-southeast-2\n", name, name, typ, account)
}

func TestNamingErrorsDoNotDependOnDefinitionOrder(t *testing.T) {
	files := map[string]string{
		"config.yaml":  "kind: config\nname: demo\n",
		"dev.yaml":     envYAML("dev", "development", "123456789012"),
		"dev-eu.yaml":  envYAML("dev-eu", "development", "123456789012"),
		"sandbox.yaml": envYAML("sandbox", "development", "123456789012"),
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
