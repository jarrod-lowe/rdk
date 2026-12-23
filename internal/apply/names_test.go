package apply

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func envYAML(name, typ, account string) string {
	return "kind: environment\nname: " + name + "\ndescription: " + name + "\ntype: " + typ + "\naccount: \"" + account + "\"\nregion: ap-southeast-2\n"
}

func bucketYAMLNamed(name string) string {
	return "kind: s3-bucket\nname: " + name + "\ndescription: b\n"
}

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
		"rdk/dev.yaml": envYAML("dev", "development", "123456789012"), "rdk/prod.yaml": envYAML("prod", "production", "210987654321"),
	})
	tb, ds := NameTable(defs, naming.Default{})
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	want := map[string]string{
		"dev/photos/name":                 "demo-dev-photos-123456789012",
		"dev/thumbnailer/name":            "demo-dev-thumbnailer",
		"dev/thumbnailer/role_name":       "demo-dev-thumbnailer",
		"dev/thumbnailer/log_group_name":  "/demo/dev/thumbnailer",
		"prod/photos/name":                "demo-prod-photos-210987654321",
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
		"rdk/b.yaml":       bucketYAMLNamed(long),
		"rdk/dev.yaml":     envYAML("dev", "development", "123456789012"),
		"rdk/sandbox.yaml": envYAML("sandbox", "development", "123456789012"),
	})
	tb, ds := NameTable(defs, naming.Default{})
	if len(ds) != 1 || ds[0].Code != diag.CodeNameNotPossible {
		t.Fatalf("diagnostics = %+v", ds)
	}
	d := ds[0]
	if d.File != "b.yaml" || d.Field != "name" {
		t.Errorf("file/field = %s/%s", d.File, d.Field)
	}
	for _, w := range []string{"sandbox", "bucket", "demo-sandbox-" + long + "-123456789012", "66 bytes", "limit of 63"} {
		if !strings.Contains(d.Summary, w) {
			t.Errorf("summary %q lacks %q", d.Summary, w)
		}
	}
	// 66 over 63 by 3: the resource name may be 37 characters in sandbox.
	if !strings.Contains(d.Hint, "37") || !strings.Contains(d.Hint, "project") {
		t.Errorf("hint = %q", d.Hint)
	}
	if got, ok := tb.Get("dev", long, "name"); !ok || len(got) != 62 {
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
		"rdk/dev.yaml": envYAML("dev", "development", "123456789012"),
	})
}

func TestEqualNamesForDifferentResourcesAreTheUsersClash(t *testing.T) {
	_, ds := NameTable(twoBucketsOneEnv(t), fakePolicy{name: constName("same-name")})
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
		"rdk/eu-photos.yaml": bucketYAMLNamed("eu-photos"), "rdk/photos.yaml": photosYAML,
		"rdk/dev.yaml": envYAML("dev", "development", "123456789012"), "rdk/dev-eu.yaml": envYAML("dev-eu", "development", "123456789012"),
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
		"rdk/thumbnailer.yaml": lambdaYAML, "rdk/dev.yaml": envYAML("dev", "development", "123456789012"),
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
	_, ds := NameTable(twoBucketsOneEnv(t), fakePolicy{name: constName("same-name"), silent: true})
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
	files := map[string]string{"rdk/dev.yaml": envYAML("dev", "development", "123456789012")}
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
		envDef("dev", "123456789012"),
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
		"rdk/dev.yaml":    envYAML("dev", "development", "123456789012"), "rdk/stage.yaml": envYAML("stage", "stage", "123456789012"),
	})
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
}

func TestRunReportsNamingErrorsAndPublishesNothing(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/b.yaml":   bucketYAMLNamed(strings.Repeat("x", 45)),
		"rdk/dev.yaml": envYAML("dev", "development", "123456789012"),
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
		"rdk/dev.yaml":         envYAML("dev", "development", "123456789012"),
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
		"rdk/dev.yaml":          envYAML("dev", "development", "123456789012"),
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
		"rdk/dev.yaml":          envYAML("dev", "development", "123456789012"),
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
	files := map[string]string{"rdk/dev.yaml": envYAML("dev", "development", "123456789012")}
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
// execution role, log group), not alphabetically by module input.
func TestNameTableKeepsTheKindsOrder(t *testing.T) {
	defs := defsOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaYAML, "rdk/dev.yaml": envYAML("dev", "development", "123456789012"),
	})
	tb, ds := NameTable(defs, naming.Default{})
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	var got []string
	for _, it := range tb.Names("dev", "thumbnailer") {
		got = append(got, it.Label)
	}
	if want := []string{"function", "execution role", "log group"}; !slices.Equal(got, want) {
		t.Errorf("labels = %v, want %v", got, want)
	}
}
