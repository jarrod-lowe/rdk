package apply

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func envYAML(name, typ, account string) string {
	return "kind: environment\nname: " + name + "\ndescription: " + name + "\ntype: " + typ + "\naccount: " + account + "\n"
}

func bucketYAMLNamed(name string) string {
	return "kind: s3-bucket\nname: " + name + "\ndescription: b\n"
}

// globalBucketYAML is a bucket named in S3's global namespace.
func globalBucketYAML(name string) string { return bucketYAMLNamed(name) + "account_local: false\n" }

// defsOf parses a repo of the given files (plus config, project "demo").
func defsOf(t *testing.T, files map[string]string) []parse.Definition {
	t.Helper()
	defs, _, err := parse.Dir(repoOf(t, files), DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	return defs
}

func codes(ds []diag.Diagnostic) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Code)
	}
	return out
}

func TestNameTableForLambdaAndBucketInTwoEnvironments(t *testing.T) {
	defs := defsOf(t, map[string]string{
		"rdk/photos.yaml": photosYAML, "rdk/thumbnailer.yaml": lambdaYAML,
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"), "rdk/prod.yaml": envYAML("prod", "prod", "workloads-prod"),
	})
	tb, ds := NameTable(defs, naming.Default{})
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	want := map[string]string{
		"dev/photos/name":                 "demo-dev-photos-{account}-{region}-an",
		"dev/thumbnailer/name":            "demo-dev-thumbnailer",
		"dev/thumbnailer/role_name":       "demo-dev-thumbnailer",
		"dev/thumbnailer/log_group_name":  "/demo/dev/thumbnailer",
		"prod/photos/name":                "demo-prod-photos-{account}-{region}-an",
		"prod/thumbnailer/log_group_name": "/demo/prod/thumbnailer",
	}
	for k, w := range want {
		p := strings.Split(k, "/")
		if got, _ := tb.Get(p[0], p[1], p[2]); got != w {
			t.Errorf("%s = %q, want %q", k, got, w)
		}
	}
	if got := tb.Environments(); len(got) != 2 {
		t.Errorf("environments = %v", got)
	}
}

func TestNoEnvironmentsMeansNoNamingAndNoErrors(t *testing.T) {
	defs := defsOf(t, map[string]string{"rdk/photos.yaml": photosYAML})
	tb, ds := NameTable(defs, failingPolicy{t})
	if len(ds) != 0 || len(tb.Environments()) != 0 {
		t.Fatalf("table %v, diagnostics %+v", tb.Environments(), ds)
	}
}

type failingPolicy struct{ t *testing.T }

func (p failingPolicy) NewNamer() naming.Namer {
	p.t.Error("the namer was created with no environments")
	return nil
}

func TestBucketTooLongInOneEnvironmentOnly(t *testing.T) {
	// demo-<env>-<name>-<12 digit account>: 19 + len(env) + len(name). With a
	// 40 character name, dev gives 62 bytes (fits 63) and sandbox gives 66.
	long := strings.Repeat("x", 40)
	defs := defsOf(t, map[string]string{
		"rdk/b.yaml":       globalBucketYAML(long),
		"rdk/dev.yaml":     envYAML("dev", "dev", "workloads-dev"),
		"rdk/sandbox.yaml": envYAML("sandbox", "dev", "workloads-dev"),
	})
	tb, ds := NameTable(defs, naming.Default{})
	if len(ds) != 1 || ds[0].Code != diag.CodeNameNotPossible {
		t.Fatalf("diagnostics = %+v", ds)
	}
	d := ds[0]
	if d.File != "b.yaml" || d.Field != "name" {
		t.Errorf("file/field = %s/%s", d.File, d.Field)
	}
	for _, w := range []string{"sandbox", "bucket", "demo-sandbox-" + long + "-{account}", "66 bytes", "limit of 63"} {
		if !strings.Contains(d.Summary, w) {
			t.Errorf("summary %q lacks %q", d.Summary, w)
		}
	}
	// 66 over 63 by 3: the resource name may be 37 characters in sandbox.
	if !strings.Contains(d.Hint, "37") || !strings.Contains(d.Hint, "project") {
		t.Errorf("hint = %q", d.Hint)
	}
	if got, ok := tb.Get("dev", long, "name"); !ok || len(got) != 62-12+len(naming.AccountPlaceholder) {
		t.Errorf("dev name = %q, %v", got, ok)
	}
	if _, ok := tb.Get("sandbox", long, "name"); ok {
		t.Error("sandbox has a name")
	}
}

type fakePolicy struct {
	name   func(naming.NameRequest) (string, error)
	track  func(naming.NameRequest) naming.NameRequest // what to report to the tracker; nil: the request
	silent bool                                        // never report clashes
	// rdk sends rdk's own names (the roles and stack) through name as well.
	// By default they get a distinct valid name and never fail: these tests
	// are about the resources' names, and a policy that gives everything one
	// name would otherwise also clash rdk's three with each other.
	rdk bool
	// path answers RolePath; nil gives the default policy's.
	path func(project string, env naming.Environment) (string, error)
	// parameters is the same for ParameterPath.
	parameters func(project string, env naming.Environment) (string, error)
	// published, projectPublished and publishedName are the same for the three about
	// published addresses.
	published        func(env naming.Environment) (string, error)
	projectPublished func(project string, env naming.Environment) (string, error)
	publishedName    func(project string, env naming.Environment, address, value string) (string, error)
}

func (p fakePolicy) NewNamer() naming.Namer { return &fakeNamer{p: p} }

type fakeNamer struct {
	p fakePolicy
	t naming.Tracker
}

func (n *fakeNamer) Name(req naming.NameRequest) (string, error) {
	var name string
	var err error
	if req.Data.Resource == bootstrap.Resource && !n.p.rdk {
		name = "fake-" + req.Data.Environment.Name + "-rdk-" + req.Data.Qualifier
	} else if name, err = n.p.name(req); err != nil {
		return "", err
	}
	tr := req
	if n.p.track != nil {
		tr = n.p.track(req)
	}
	n.t.Add(tr, name)
	return name, nil
}

func (n *fakeNamer) RolePath(project string, env naming.Environment) (string, error) {
	if n.p.path != nil {
		return n.p.path(project, env)
	}
	return naming.Default{}.NewNamer().RolePath(project, env)
}

func (n *fakeNamer) ParameterPath(project string, env naming.Environment) (string, error) {
	if n.p.parameters != nil {
		return n.p.parameters(project, env)
	}
	return naming.Default{}.NewNamer().ParameterPath(project, env)
}

func (n *fakeNamer) PublishedPath(env naming.Environment) (string, error) {
	if n.p.published != nil {
		return n.p.published(env)
	}
	return naming.Default{}.NewNamer().PublishedPath(env)
}

func (n *fakeNamer) ProjectPublishedPath(project string, env naming.Environment) (string, error) {
	if n.p.projectPublished != nil {
		return n.p.projectPublished(project, env)
	}
	return naming.Default{}.NewNamer().ProjectPublishedPath(project, env)
}

func (n *fakeNamer) PublishedName(project string, env naming.Environment, address, value string) (string, error) {
	if n.p.publishedName != nil {
		return n.p.publishedName(project, env, address, value)
	}
	return naming.Default{}.NewNamer().PublishedName(project, env, address, value)
}

func (n *fakeNamer) Clashes() []naming.Clash {
	if n.p.silent {
		return nil
	}
	return n.t.Clashes()
}

func constName(s string) func(naming.NameRequest) (string, error) {
	return func(naming.NameRequest) (string, error) { return s, nil }
}

func twoBucketsOneEnv(t *testing.T) []parse.Definition {
	return defsOf(t, map[string]string{
		"rdk/photos.yaml": photosYAML, "rdk/docs.yaml": bucketYAMLNamed("docs"),
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"),
	})
}

func TestEqualNamesForDifferentResourcesAreTheUsersClash(t *testing.T) {
	_, ds := NameTable(twoBucketsOneEnv(t), fakePolicy{name: constName("demo-dev-same-name")})
	if got := codes(ds); len(got) != 1 || got[0] != diag.CodeNameClash {
		t.Fatalf("diagnostics = %+v", ds)
	}
	d := ds[0]
	for _, w := range []string{"docs", "photos", "dev", "bucket", "same-name"} {
		if !strings.Contains(d.Summary, w) {
			t.Errorf("summary %q lacks %q", d.Summary, w)
		}
	}
	if !strings.Contains(d.Hint, "rename") {
		t.Errorf("hint = %q", d.Hint)
	}
}

func TestDefaultPolicyDashCollisionAcrossEnvironmentsIsReported(t *testing.T) {
	// demo-dev-eu-photos-<acct> from env dev + bucket eu-photos, and from env
	// dev-eu + bucket photos.
	defs := defsOf(t, map[string]string{
		"rdk/eu-photos.yaml": globalBucketYAML("eu-photos"), "rdk/photos.yaml": globalBucketYAML("photos"),
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"), "rdk/dev-eu.yaml": envYAML("dev-eu", "dev", "workloads-dev"),
	})
	_, ds := NameTable(defs, naming.Default{})
	if got := codes(ds); len(got) != 1 || got[0] != diag.CodeNameClash {
		t.Fatalf("diagnostics = %+v", ds)
	}
	for _, w := range []string{"dev-eu", "eu-photos", "photos"} {
		if !strings.Contains(ds[0].Summary, w) {
			t.Errorf("summary %q lacks %q", ds[0].Summary, w)
		}
	}
}

func TestEqualNamesFromOneResourceInOneEnvironmentAreInternal(t *testing.T) {
	defs := defsOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaYAML, "rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"),
	})
	// Equal names in one tracked namespace for the function and its role: a
	// kind that asked twice in one namespace without qualifiers.
	p := fakePolicy{
		name:  constName("demo-dev-thumbnailer"),
		track: func(r naming.NameRequest) naming.NameRequest { r.Namespace = "one"; return r },
	}
	_, ds := NameTable(defs, p)
	found := false
	for _, d := range ds {
		if d.Code == diag.CodeInternal && strings.Contains(d.Summary, "thumbnailer") {
			found = true
		}
		if d.Code == diag.CodeNameClash {
			t.Errorf("a same-resource clash was reported as the user's: %+v", d)
		}
	}
	if !found {
		t.Fatalf("diagnostics = %+v", ds)
	}
}

func TestAPolicyThatBreaksItsShapeIsInternal(t *testing.T) {
	_, ds := NameTable(twoBucketsOneEnv(t), fakePolicy{name: func(r naming.NameRequest) (string, error) { return "Not_Valid_" + r.Data.Resource, nil }})
	if len(ds) != 2 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	for _, d := range ds {
		if d.Code != diag.CodeInternal || !strings.Contains(d.Summary, "naming policy returned") || !strings.Contains(d.Summary, "Not_Valid_") {
			t.Errorf("diagnostic = %+v", d)
		}
	}
}

func TestAPolicyThatDoesNotReportItsClashesIsCaught(t *testing.T) {
	_, ds := NameTable(twoBucketsOneEnv(t), fakePolicy{name: constName("demo-dev-same-name"), silent: true})
	if len(ds) != 1 || ds[0].Code != diag.CodeInternal || !strings.Contains(ds[0].Summary, "naming policy returned") {
		t.Fatalf("diagnostics = %+v", ds)
	}
}

func TestAPolicyErrorIsNameNotPossible(t *testing.T) {
	p := fakePolicy{name: func(naming.NameRequest) (string, error) { return "", errors.New("no way") }}
	_, ds := NameTable(twoBucketsOneEnv(t), p)
	if got := codes(ds); len(got) != 2 || got[0] != diag.CodeNameNotPossible {
		t.Fatalf("diagnostics = %+v", ds)
	}
	if !strings.Contains(ds[0].Summary, "no way") {
		t.Errorf("summary = %q", ds[0].Summary)
	}
}

func TestNamingDiagnosticsAreSortedWhateverTheDefinitionOrder(t *testing.T) {
	files := map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev")}
	for _, n := range []string{"echo", "alpha", "delta", "bravo", "charlie"} {
		files["rdk/"+n+".yaml"] = bucketYAMLNamed(n)
	}
	defs := defsOf(t, files)
	fail := fakePolicy{name: func(naming.NameRequest) (string, error) { return "", errors.New("x") }}
	_, want := NameTable(defs, fail)
	if len(want) != 5 {
		t.Fatalf("diagnostics = %d, want 5", len(want))
	}
	for i := 1; i < len(want); i++ {
		if want[i-1].File > want[i].File {
			t.Fatalf("not sorted by file: %v then %v", want[i-1].File, want[i].File)
		}
	}
	rev := slices.Clone(defs)
	slices.Reverse(rev)
	_, got := NameTable(rev, fail)
	if !slices.EqualFunc(want, got, func(a, b diag.Diagnostic) bool { return a.File == b.File && a.Summary == b.Summary }) {
		t.Fatalf("order depends on the definitions' order:\n%+v\n%+v", want, got)
	}
}

// twoNames is a Named kind that lists one input twice, which Table.Set would
// silently collapse into one.
type twoNames struct{}

func (twoNames) Name() string                                      { return "twice" }
func (twoNames) Schema() schema.Kind                               { return schema.Kind{Name: "twice"} }
func (twoNames) ModuleFS() fs.FS                                   { return nil }
func (twoNames) ModuleCall(map[string]any) (map[string]any, error) { return nil, nil }
func (twoNames) NameInputs() []string                              { return []string{"name"} }
func (twoNames) NameNeeds(map[string]any, naming.Environment) ([]naming.Need, error) {
	n := naming.Need{Input: "name", Label: "a", Namespace: "ns", Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}}
	m := n
	m.Label = "b"
	return []naming.Need{n, m}, nil
}

func TestAKindListingOneInputTwiceIsInternal(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		envDef("dev", "workloads-dev"),
		{Kind: "twice", Name: "x", File: "x.yaml", Attrs: map[string]any{"name": "x"}},
	}
	lookup := func(string) (kind.Kind, bool) { return twoNames{}, true }
	_, ds := nameTable(defs, naming.Default{}, lookup)
	found := false
	for _, d := range ds {
		if d.Code == diag.CodeInternal && strings.Contains(d.Summary, `"name"`) && strings.Contains(d.Summary, "twice") {
			found = true
		}
	}
	if !found {
		t.Fatalf("diagnostics = %+v", ds)
	}
}

func TestRunWithTwoEnvironmentsSucceeds(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/photos.yaml": photosYAML,
		"rdk/dev.yaml":    envYAML("dev", "dev", "workloads-dev"), "rdk/stage.yaml": envYAML("stage", "stage", "workloads-dev"),
	})
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
}

func TestRunReportsNamingErrorsAndPublishesNothing(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/b.yaml":   bucketYAMLNamed(strings.Repeat("x", 45)),
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"),
	})
	_, err := Run(m, "v")
	wantCodes(t, err, diag.CodeNameNotPossible)
	if _, err := m.ReadDir(ManagedDir); err == nil {
		t.Error("managed dir exists after a failed apply")
	}
}

// Every error in one run: a naming failure does not hide a connection error.
func TestRunReportsNamingAndConnectionErrorsTogether(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/b.yaml":           bucketYAMLNamed(strings.Repeat("x", 45)),
		"rdk/thumbnailer.yaml": lambdaWith("connections:\n  nowhere: [{}]\n"),
		"rdk/dev.yaml":         envYAML("dev", "dev", "workloads-dev"),
	})
	_, err := Run(m, "v")
	// Sorted as one set, by file: b.yaml, then thumbnailer.yaml.
	wantCodes(t, err, diag.CodeNameNotPossible, diag.CodeConnectionTargetUnknown)
	if _, err := m.ReadDir(ManagedDir); err == nil {
		t.Error("managed dir exists after a failed apply")
	}
}

// A bucket that cannot be named is a naming error, and its connection adds
// neither a size error nor a size warning: the lengths it cannot know are the
// naming error's doing.
func TestRunAnUnnameableTargetAddsNoSizeDiagnostic(t *testing.T) {
	long := strings.Repeat("x", 45)
	files := map[string]string{
		"rdk/dev.yaml":          envYAML("dev", "dev", "workloads-dev"),
		"rdk/" + long + ".yaml": bucketYAMLNamed(long),
		"rdk/b01.yaml":          bucketYAMLNamed("b01"),
	}
	files["rdk/thumbnailer.yaml"] = lambdaWith("connections:\n  " + long + ": [{}]\n  b01: [{}]\n")
	_, err := Run(repoOf(t, files), "v")
	wantCodes(t, err, diag.CodeNameNotPossible)
}

// A naming failure on a resource the Lambda does not connect to must not hide
// a size error in the Lambda's own connections: 59 named buckets exceed the
// quota whatever happens to the unrelated one.
func TestRunNamingFailureElsewhereDoesNotHideASizeError(t *testing.T) {
	long := strings.Repeat("x", 45)
	files := map[string]string{
		"rdk/dev.yaml":          envYAML("dev", "dev", "workloads-dev"),
		"rdk/" + long + ".yaml": bucketYAMLNamed(long), // not connected
	}
	conns := "connections:\n"
	for i := 1; i < 60; i++ {
		b := fmt.Sprintf("b%02d", i)
		files["rdk/"+b+".yaml"] = bucketYAMLNamed(b)
		conns += "  " + b + ": [{}]\n"
	}
	files["rdk/thumbnailer.yaml"] = lambdaWith(conns)
	_, err := Run(repoOf(t, files), "v")
	wantCodes(t, err, diag.CodeEnvironmentTooLarge, diag.CodeNameNotPossible)
}

// With no environment the no-environments warning already says names and
// lengths are unknown, so a connection adds no second warning about it.
func TestRunWithoutEnvironmentsWarnsOnceNotAboutSizes(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaWith("connections:\n  photos: [{ profile: read-only }]\n"),
		"rdk/photos.yaml":      photosYAML,
		"go.mod":               goModText,
	})
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, w := range res.Warnings {
		if w.Code == diag.CodeGoModIncomplete { // goModText is only a module line; not what this test is about
			continue
		}
		codes = append(codes, w.Code)
	}
	if !slices.Equal(codes, []string{diag.CodeNoEnvironments}) {
		t.Errorf("warnings = %v, want only no-environments", codes)
	}
}

// The same connections with every name possible do exceed the quota, so the
// test above holds something back.
func TestRunSizeCheckStillRunsWhenNamingSucceeds(t *testing.T) {
	files := map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev")}
	conns := "connections:\n"
	for i := 1; i < 60; i++ {
		b := fmt.Sprintf("b%02d", i)
		files["rdk/"+b+".yaml"] = bucketYAMLNamed(b)
		conns += "  " + b + ": [{}]\n"
	}
	files["rdk/thumbnailer.yaml"] = lambdaWith(conns)
	_, err := Run(repoOf(t, files), "v")
	wantCodes(t, err, diag.CodeEnvironmentTooLarge)
}

// A resource's names are listed in the order its kind declared them (function,
// execution role, log group, alarm), not alphabetically by module input.
func TestNameTableKeepsTheKindsOrder(t *testing.T) {
	defs := defsOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaYAML, "rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"),
	})
	tb, ds := NameTable(defs, naming.Default{})
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	var got []string
	for _, it := range tb.Names("dev", "thumbnailer") {
		got = append(got, it.Label)
	}
	if want := []string{"function", "execution role", "log group", "alarm for errors"}; !slices.Equal(got, want) {
		t.Errorf("labels = %v, want %v", got, want)
	}
}

// A name holds placeholders and no account number or region: those are the
// deployment's data, not the definitions'.
func TestNamesHoldNoAccountNumberOrRegion(t *testing.T) {
	defs := defsOf(t, map[string]string{
		"rdk/photos.yaml": photosYAML, "rdk/docs.yaml": globalBucketYAML("docs"),
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"),
	})
	tb, ds := NameTable(defs, naming.Default{})
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	if name, _ := tb.Get("dev", "photos", "name"); name != "demo-dev-photos-{account}-{region}-an" {
		t.Errorf("account-local name = %q", name)
	}
	if name, _ := tb.Get("dev", "docs", "name"); name != "demo-dev-docs-{account}" {
		t.Errorf("global name = %q", name)
	}
}

// The same global bucket name asked for in two accounts is two buckets: with
// the account in the placeholder, the data-free run tells them apart by the
// account name, and a name that is equal for the same account is a clash.
func TestEqualPlaceholderNamesInDifferentAccountsDoNotClash(t *testing.T) {
	defs := func(accB string) []parse.Definition {
		return []parse.Definition{
			{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
			{Kind: "s3-bucket", Name: "eu-photos", File: "eu-photos.yaml", Attrs: map[string]any{"name": "eu-photos", "account_local": false}},
			{Kind: "s3-bucket", Name: "photos", File: "photos.yaml", Attrs: map[string]any{"name": "photos", "account_local": false}},
			envDef("dev", "acct-a"), envDef("dev-eu", accB),
		}
	}
	if _, ds := NameTable(defs("acct-b"), naming.Default{}); len(ds) != 0 {
		t.Fatalf("different account names clashed: %+v", ds)
	}
	if _, ds := NameTable(defs("acct-a"), naming.Default{}); len(ds) != 1 || ds[0].Code != diag.CodeNameClash {
		t.Fatalf("the same account name must clash: %+v", ds)
	}
}

// deploymentOf is a deployment whose environments sit in the named accounts
// (environment name to account name), with the given numbers.
func deploymentOf(file string, accounts map[string]string, envs map[string]string) deployment.Deployment {
	d := deployment.Deployment{File: file, Accounts: accounts, Environments: map[string]deployment.DeployedEnvironment{}}
	for e, acct := range envs {
		d.Environments[e] = deployment.DeployedEnvironment{AccountName: acct, Account: accounts[acct], Region: "ap-southeast-2", File: file}
	}
	return d
}

func clashDefs() []parse.Definition {
	return []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		{Kind: "s3-bucket", Name: "eu-photos", File: "eu-photos.yaml", Attrs: map[string]any{"name": "eu-photos"}},
		{Kind: "s3-bucket", Name: "photos", File: "photos.yaml", Attrs: map[string]any{"name": "photos"}},
		envDef("dev", "acct-a"), envDef("dev-eu", "acct-b"),
	}
}

// Two account names that one deployment maps to one number are one account:
// demo-dev-eu-photos-<n> from dev's eu-photos and from dev-eu's photos is one
// bucket name, which the definitions alone cannot see.
func TestNameClashesFindsWhatOnlyAnAccountNumberShows(t *testing.T) {
	envs := map[string]string{"dev": "acct-a", "dev-eu": "acct-b"}
	if _, ds := NameTable(clashDefs(), naming.Default{}); len(ds) != 0 {
		t.Fatalf("the definitions alone clash: %+v", ds)
	}
	same := deploymentOf("rdk/deployments/github.com/acme/app.yaml", map[string]string{"acct-a": "111111111111", "acct-b": "111111111111"}, envs)
	ds := NameClashes(clashDefs(), []deployment.Deployment{same}, naming.Default{})
	if len(ds) != 1 || ds[0].Code != diag.CodeNameClash {
		t.Fatalf("diagnostics = %+v", ds)
	}
	d := ds[0]
	if d.File != "rdk/deployments/github.com/acme/app.yaml" {
		t.Errorf("file = %q, want the deployment file", d.File)
	}
	for _, w := range []string{"eu-photos", "photos", "dev-eu", "acct-a", "acct-b"} {
		if !strings.Contains(d.Summary+d.Hint, w) {
			t.Errorf("%q lacks %q", d.Summary+d.Hint, w)
		}
	}
	for _, num := range []string{"111111111111"} {
		if strings.Contains(d.Summary, num) {
			t.Errorf("summary shows the account number: %q", d.Summary)
		}
	}
	different := deploymentOf("rdk/deployments/github.com/acme/app.yaml", map[string]string{"acct-a": "111111111111", "acct-b": "222222222222"}, envs)
	if ds := NameClashes(clashDefs(), []deployment.Deployment{different}, naming.Default{}); len(ds) != 0 {
		t.Fatalf("different numbers clashed: %+v", ds)
	}
}

// Each deployment is checked on its own: one that shares a number clashes and
// one that does not is quiet, and the result does not depend on the order of
// the deployments or the definitions.
func TestNameClashesPerDeploymentAndInAnyOrder(t *testing.T) {
	envs := map[string]string{"dev": "acct-a", "dev-eu": "acct-b"}
	bad := deploymentOf("rdk/deployments/github.com/acme/bad.yaml", map[string]string{"acct-a": "111111111111", "acct-b": "111111111111"}, envs)
	good := deploymentOf("rdk/deployments/github.com/acme/good.yaml", map[string]string{"acct-a": "333333333333", "acct-b": "444444444444"}, envs)
	also := deploymentOf("rdk/deployments/github.com/zed/also.yaml", map[string]string{"acct-a": "555555555555", "acct-b": "555555555555"}, envs)
	want := NameClashes(clashDefs(), []deployment.Deployment{bad, good, also}, naming.Default{})
	if len(want) != 2 || want[0].File != "rdk/deployments/github.com/acme/bad.yaml" || want[1].File != "rdk/deployments/github.com/zed/also.yaml" {
		t.Fatalf("diagnostics = %+v", want)
	}
	rev := slices.Clone(clashDefs())
	slices.Reverse(rev)
	got := NameClashes(rev, []deployment.Deployment{also, good, bad}, naming.Default{})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reordered:\n%+v\nwant\n%+v", got, want)
	}
}

// A clash the definitions alone already show is reported once, by NameTable,
// and not again for the deployment.
func TestNameClashesDoesNotRepeatWhatNameTableReports(t *testing.T) {
	defs := clashDefs()
	for _, d := range defs[1:3] {
		d.Attrs["account_local"] = false // a global name does not depend on the region
	}
	defs[4] = envDef("dev-eu", "acct-a") // the same account name: a clash without any number
	if _, ds := NameTable(defs, naming.Default{}); len(ds) != 1 {
		t.Fatalf("NameTable = %+v", ds)
	}
	dep := deploymentOf("rdk/deployments/github.com/acme/app.yaml", map[string]string{"acct-a": "111111111111"}, map[string]string{"dev": "acct-a", "dev-eu": "acct-a"})
	if ds := NameClashes(defs, []deployment.Deployment{dep}, naming.Default{}); len(ds) != 0 {
		t.Fatalf("repeated: %+v", ds)
	}
}

// An account-local name leaves 32 characters for project, environment and
// resource, whatever the region, and a global one 50. The advice to give up the
// reserved name is only for a bucket that has one.
func TestBucketNameLengthLimits(t *testing.T) {
	prefix := len("demo-dev-")
	for _, c := range []struct {
		name  string
		yaml  func(string) string
		limit int
	}{{"account-local", bucketYAMLNamed, 32}, {"global", globalBucketYAML, 50}} {
		t.Run(c.name, func(t *testing.T) {
			table := func(n int) (naming.Table, []diag.Diagnostic) {
				return NameTable(defsOf(t, map[string]string{
					"rdk/b.yaml": c.yaml(strings.Repeat("x", n)), "rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"),
				}), naming.Default{})
			}
			fits := c.limit - prefix
			tb, ds := table(fits)
			if len(ds) != 0 {
				t.Fatalf("%d characters: %+v", c.limit, ds)
			}
			name, _ := tb.Get("dev", strings.Repeat("x", fits), "name")
			if got := len(naming.Expand(name, "123456789012", "ap-southeast-2")); got != 63 {
				t.Errorf("the longest name is %d characters in the longest region, want 63", got)
			}
			_, ds = table(fits + 1)
			if len(ds) != 1 || ds[0].Code != diag.CodeNameNotPossible {
				t.Fatalf("%d characters: %+v", c.limit+1, ds)
			}
			d := ds[0]
			if !strings.Contains(d.Hint, fmt.Sprintf("at most %d characters", fits)) {
				t.Errorf("hint = %q", d.Hint)
			}
			local := c.limit == 32
			if got := strings.Contains(d.Hint, "account_local: false"); got != local {
				t.Errorf("hint mentions account_local: %v, want %v: %q", got, local, d.Hint)
			}
			if got := strings.Contains(d.Summary, "-{account}-{region}-an") && strings.Contains(d.Summary, "31 of the 63"); got != local {
				t.Errorf("summary explains the suffix: %v, want %v: %q", got, local, d.Summary)
			}
		})
	}
}

// The suffix is AWS's rule and not the policy's choice, so no policy sees it.
func TestThePolicyIsNotToldOfTheSuffix(t *testing.T) {
	var asked []naming.NameRequest
	p := fakePolicy{name: func(r naming.NameRequest) (string, error) {
		asked = append(asked, r)
		return "demo-dev-any-name", nil
	}}
	tb, ds := NameTable(defsOf(t, map[string]string{"rdk/photos.yaml": photosYAML, "rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev")}), p)
	if len(ds) != 0 || len(asked) != 1 {
		t.Fatalf("diagnostics %+v, requests %+v", ds, asked)
	}
	if s := asked[0].Shape; s.MaxLength != 32 || s.Global {
		t.Errorf("the policy was asked for %+v", s)
	}
	if name, _ := tb.Get("dev", "photos", "name"); name != "demo-dev-any-name-{account}-{region}-an" {
		t.Errorf("name = %q", name)
	}
}

// Within one environment the definitions alone show a clash of account-local
// names, and it is reported once, with the whole name.
func TestAccountLocalNamesClashWithinOneEnvironment(t *testing.T) {
	_, ds := NameTable(twoBucketsOneEnv(t), fakePolicy{name: constName("demo-dev-same-name")})
	if len(ds) != 1 || ds[0].Code != diag.CodeNameClash || !strings.Contains(ds[0].Summary, "same-name-{account}-{region}-an") {
		t.Fatalf("diagnostics = %+v", ds)
	}
}

// Two environments with one account name clash only if the deployment also puts
// them in one region, and the message says that it is the region.
func TestNameClashesSaysWhenItIsTheRegion(t *testing.T) {
	defs := clashDefs()
	defs[4] = envDef("dev-eu", "acct-a")
	if _, ds := NameTable(defs, naming.Default{}); len(ds) != 0 {
		t.Fatalf("the definitions alone clash: %+v", ds)
	}
	dep := deploymentOf("rdk/deployments/github.com/acme/app.yaml", map[string]string{"acct-a": "111111111111"}, map[string]string{"dev": "acct-a", "dev-eu": "acct-a"})
	ds := NameClashes(defs, []deployment.Deployment{dep}, naming.Default{})
	if len(ds) != 1 || ds[0].Code != diag.CodeNameClash {
		t.Fatalf("diagnostics = %+v", ds)
	}
	if !strings.Contains(ds[0].Summary, "ap-southeast-2") || !strings.Contains(ds[0].Hint, "different regions") {
		t.Errorf("the message does not say it is the region: %+v", ds[0])
	}
	if strings.Contains(ds[0].Summary+ds[0].Hint, "are one account") || strings.Contains(ds[0].Hint, "different account names") {
		t.Errorf("the message blames the account names: %+v", ds[0])
	}
	eu := dep.Environments["dev-eu"]
	eu.Region = "eu-west-1"
	dep.Environments["dev-eu"] = eu
	if ds := NameClashes(defs, []deployment.Deployment{dep}, naming.Default{}); len(ds) != 0 {
		t.Fatalf("different regions clashed: %+v", ds)
	}
}

// A global name and an account-local one are never equal.
func TestAGlobalAndAnAccountLocalNameDoNotClash(t *testing.T) {
	defs := clashDefs()
	defs[1].Attrs["account_local"] = false
	defs[4] = envDef("dev-eu", "acct-a")
	dep := deploymentOf("rdk/deployments/github.com/acme/app.yaml", map[string]string{"acct-a": "111111111111"}, map[string]string{"dev": "acct-a", "dev-eu": "acct-a"})
	if _, ds := NameTable(defs, naming.Default{}); len(ds) != 0 {
		t.Fatalf("NameTable = %+v", ds)
	}
	if ds := NameClashes(defs, []deployment.Deployment{dep}, naming.Default{}); len(ds) != 0 {
		t.Fatalf("NameClashes = %+v", ds)
	}
}

// rdk's own state bucket is in the same account regional namespace as an
// account-local bucket, and has the same ending, so the two can be one name.
// Only a deployment shows it: that is where the prefix is.
func TestABucketNamedLikeTheStateBucketIsAClash(t *testing.T) {
	const file = "rdk/deployments/github.com/acme/app.yaml"
	defs := func(extra ...map[string]any) []parse.Definition {
		attrs := map[string]any{"name": "photos"}
		for _, e := range extra {
			for k, v := range e {
				attrs[k] = v
			}
		}
		return []parse.Definition{
			{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
			{Kind: "s3-bucket", Name: "photos", File: "photos.yaml", Attrs: attrs},
			envDef("dev", "acct-a"), envDef("prod", "acct-b"),
		}
	}
	dep := func(prefix string) deployment.Deployment {
		d := deploymentOf(file, map[string]string{"acct-a": "111111111111", "acct-b": "222222222222"}, map[string]string{"dev": "acct-a", "prod": "acct-b"})
		d.StatePrefix = prefix
		return d
	}
	check := func(defs []parse.Definition, deps ...deployment.Deployment) []diag.Diagnostic {
		return NameClashes(defs, deps, naming.Default{})
	}

	ds := check(defs(), dep("demo-dev-photos"))
	if len(ds) != 1 {
		t.Fatalf("diagnostics = %+v, want one, for dev", ds)
	}
	d := ds[0]
	if d.Code != diag.CodeNameClash || d.File != file || d.Field != "aws.state_prefix" {
		t.Errorf("diagnostic = %+v", d)
	}
	for _, w := range []string{`"photos"`, `"dev"`, "photos.yaml", "state bucket", "demo-dev-photos-{account}-{region}-an"} {
		if !strings.Contains(d.Summary, w) {
			t.Errorf("summary %q lacks %q", d.Summary, w)
		}
	}
	for _, w := range []string{"rename", "aws.state_prefix"} {
		if !strings.Contains(d.Hint, w) {
			t.Errorf("hint %q lacks %q", d.Hint, w)
		}
	}
	if strings.Contains(d.Summary+d.Hint, "111111111111") {
		t.Errorf("the message shows the account number: %+v", d)
	}

	for name, ds := range map[string][]diag.Diagnostic{
		"another prefix":        check(defs(), dep("rdk-terraform-state")),
		"prefix one part short": check(defs(), dep("demo-dev")),
		"a global bucket":       check(defs(map[string]any{"account_local": false}), dep("demo-dev-photos")),
	} {
		if len(ds) != 0 {
			t.Errorf("%s clashed: %+v", name, ds)
		}
	}

	// Every deployment is looked at, each with its own prefix.
	other := dep("demo-prod-photos")
	other.File = "rdk/deployments/github.com/zed/app.yaml"
	ds = check(defs(), other, dep("rdk-terraform-state"), dep("demo-dev-photos"))
	if len(ds) != 2 || ds[0].File != file || ds[1].File != other.File || !strings.Contains(ds[1].Summary, `"prod"`) {
		t.Errorf("diagnostics = %+v, want dev in the first file and prod in the other", ds)
	}
}

// The roles stack's permissions are for names that begin with the project and the
// environment, so a policy that makes others would fail in the middle of a deploy.
func TestANameThePermissionsDoNotCoverIsRefused(t *testing.T) {
	defs := defsOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaYAML, "rdk/photos.yaml": photosYAML, "rdk/docs.yaml": globalBucketYAML("docs"),
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"),
	})
	p := fakePolicy{name: func(r naming.NameRequest) (string, error) {
		if r.Shape.Style == naming.Path {
			return "/dev/demo/" + r.Data.Resource, nil
		}
		return "dev-demo-" + r.Data.Resource, nil
	}}
	_, ds := NameTable(defs, p)
	for _, label := range []string{"function", "execution role", "log group", "alarm for errors", "bucket"} {
		want := `"demo-dev-"`
		if label == "log group" {
			want = `"/demo/dev/"`
		}
		n := 0
		for _, d := range ds {
			if d.Code == diag.CodeInternal && strings.Contains(d.Summary, "for the "+label+" of") && strings.Contains(d.Summary, want) {
				n++
			}
		}
		if wanted := map[bool]int{true: 2, false: 1}[label == "bucket"]; n != wanted {
			t.Errorf("%s: %d diagnostics, want %d: %+v", label, n, wanted, ds)
		}
	}
	if len(ds) != 6 {
		t.Errorf("%d diagnostics, want 6: %+v", len(ds), ds)
	}
}

// A login address is a pool's whole name, and Cognito refuses three words in it. The message
// says which of the names to change.
func TestThePoolsLoginAddress(t *testing.T) {
	const address = "https://app.example.com/"
	pool := func(name string) string {
		return "kind: user-pool\nname: " + name + "\ndescription: p\nscopes: { api: a }\nclients: { web: { description: w, return_to: [\"" + address + "\"], log_out_to: [\"" + address + "\"] } }\n"
	}
	for name, tt := range map[string]struct {
		project, env, pool string
		hint               []string // nothing if the name is fine
	}{
		"fine":                    {"demo", "dev", "people", nil},
		"63 characters":           {"demo", "dev", strings.Repeat("p", 54), nil},
		"64 characters":           {"demo", "dev", strings.Repeat("p", 55), []string{`shorten the resource name`, "at most 54 characters"}},
		"in the pool's name":      {"demo", "dev", "aws-people", []string{`change the resource's name, "aws-people": it may not have "aws" in it`}},
		"in a longer word":        {"demo", "dev", "outlaws", []string{`the resource's name, "outlaws"`, "in a longer word either"}},
		"in the project's name":   {"my-amazon", "dev", "people", []string{`change the project's name, "my-amazon": it may not have "amazon"`}},
		"in the environment's":    {"demo", "cognito", "people", []string{`change the environment's name, "cognito"`}},
		"in two names":            {"my-aws", "dev", "aws", []string{`the project's name, "my-aws", and the resource's name, "aws"`}},
		"split between two names": {"demo", "a", "ws", nil},
	} {
		defs := defsOf(t, map[string]string{"rdk/config.yaml": "kind: config\nname: " + tt.project + "\n", "rdk/pool.yaml": pool(tt.pool), "rdk/env.yaml": envYAML(tt.env, "dev", "workloads-dev")})
		_, ds := NameTable(defs, naming.Default{})
		if tt.hint == nil {
			if len(ds) != 0 {
				t.Errorf("%s: %+v", name, ds)
			}
			continue
		}
		if len(ds) != 1 || ds[0].Code != diag.CodeNameNotPossible || ds[0].File != "pool.yaml" {
			t.Errorf("%s: %+v", name, ds)
			continue
		}
		for _, h := range tt.hint {
			if !strings.Contains(ds[0].Hint, h) {
				t.Errorf("%s: %q lacks %q", name, ds[0].Hint, h)
			}
		}
	}
}
