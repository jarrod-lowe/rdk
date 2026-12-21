package connect

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// fakeConsumer receives whatever capabilities a test gives it.
type fakeConsumer struct {
	name     string
	caps     []offer.Capability
	checkKey func(string) error                                                      // nil accepts every key
	check    func(attrs map[string]any, effects []offer.Rendered) *schema.FieldError // nil: accepts everything
}

func (f fakeConsumer) Name() string                     { return f.name }
func (f fakeConsumer) Schema() schema.Kind              { return schema.Kind{Name: f.name} }
func (f fakeConsumer) Capabilities() []offer.Capability { return f.caps }
func (f fakeConsumer) CheckReceived(attrs map[string]any, effects []offer.Rendered) *schema.FieldError {
	if f.check == nil {
		return nil
	}
	return f.check(attrs, effects)
}
func (f fakeConsumer) CheckKey(k string) error {
	if f.checkKey == nil {
		return nil
	}
	return f.checkKey(k)
}
func (f fakeConsumer) ConnectionInputs([]offer.Rendered) (map[string]any, error) {
	return nil, nil
}

// fakeTarget offers a "profile" setting (read or write, default read) and
// effects shaped like a bucket's. effects, when set, replaces them, so a test
// can return something deliberately wrong.
type fakeTarget struct {
	name     string
	requires []offer.Capability
	effects  func(target string, settings map[string]any, caps []offer.Capability) ([]offer.Effect, error)
	gotCaps  *[]offer.Capability
	called   *int
}

func (f fakeTarget) Name() string        { return f.name }
func (f fakeTarget) Schema() schema.Kind { return schema.Kind{Name: f.name} }
func (f fakeTarget) Offer() offer.Offer {
	return offer.Offer{
		Description: "fake", Requires: f.requires,
		Settings: []schema.Field{{Name: "profile", Type: schema.StringType, Choices: []string{"read", "write"},
			Default: "read", Description: "d", Example: "read"}},
	}
}
func (f fakeTarget) Effects(target string, _, settings map[string]any, caps []offer.Capability) ([]offer.Effect, error) {
	if f.called != nil {
		*f.called++
	}
	if f.gotCaps != nil {
		*f.gotCaps = caps
	}
	if f.effects != nil {
		return f.effects(target, settings, caps)
	}
	out := []offer.Effect{offer.Policy("Allow", []string{"s3:Get"}, []offer.Value{offer.RefTo("arn", "/*")})}
	if offer.Has(caps, offer.KeyValue) {
		out = append(out, offer.Pair(strings.ToUpper(target)+"_ARN", offer.RefTo("arn", ""), 76))
	}
	return out, nil
}

// bare is a kind with no offer.
type bare struct{ name string }

func (b bare) Name() string        { return b.name }
func (b bare) Schema() schema.Kind { return schema.Kind{Name: b.name} }

type kinds map[string]kind.Kind

func (k kinds) lookup(n string) (kind.Kind, bool) { v, ok := k[n]; return v, ok }

var both = []offer.Capability{offer.Principal, offer.KeyValue}

func stdKinds() kinds {
	return kinds{
		"consumer": fakeConsumer{name: "consumer", caps: both},
		"target":   fakeTarget{name: "target", requires: []offer.Capability{offer.Principal}},
		"config":   bare{"config"},
		"plain":    bare{"plain"},
	}
}

func def(k, name, file string, conns ...parse.Connection) parse.Definition {
	return parse.Definition{Kind: k, Name: name, File: file, Attrs: map[string]any{"name": name}, Connections: conns}
}

func conn(target string, settings map[string]any) parse.Connection {
	return parse.Connection{Target: target, Settings: settings}
}

func only(t *testing.T, ds []diag.Diagnostic, code string) diag.Diagnostic {
	t.Helper()
	if len(ds) != 1 || ds[0].Code != code {
		t.Fatalf("want exactly one %q diagnostic, got %+v", code, ds)
	}
	return ds[0]
}

func TestRenderRefIsTheOnlyFormat(t *testing.T) {
	if got, want := renderRef("photos", "arn", "/*"), "${module.photos.arn}/*"; got != want {
		t.Errorf("renderRef = %q, want %q", got, want)
	}
	if got, want := renderRef("photos", "name", ""), "${module.photos.name}"; got != want {
		t.Errorf("renderRef = %q, want %q", got, want)
	}
}

func TestResolveBuildsLinksWithDefaultsAndRenderedEffects(t *testing.T) {
	defs := []parse.Definition{
		def("config", "demo", "config.yaml"),
		def("target", "photos", "photos.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("photos", map[string]any{})),
	}
	g, ds := resolve(defs, stdKinds().lookup)
	if len(ds) != 0 {
		t.Fatalf("diagnostics: %+v", ds)
	}
	n, ok := g.Node("thumb")
	if !ok || len(n.Out) != 1 {
		t.Fatalf("thumb node = %+v, %v", n, ok)
	}
	l := n.Out[0]
	if l.Target != "photos" || l.TargetKind != "target" {
		t.Errorf("link = %+v", l)
	}
	if !reflect.DeepEqual(l.Settings, map[string]any{"profile": "read"}) {
		t.Errorf("settings = %v, want the default applied", l.Settings)
	}
	if len(l.Effects) != 2 || len(l.Rendered) != 2 {
		t.Fatalf("effects %d, rendered %d, want 2 each", len(l.Effects), len(l.Rendered))
	}
	p, ok := l.Rendered[0].Policy()
	if !ok || !reflect.DeepEqual(p.Resources, []string{"${module.photos.arn}/*"}) {
		t.Errorf("rendered policy = %+v", p)
	}
	kv, ok := l.Rendered[1].Pair()
	if !ok || kv.Value != "${module.photos.arn}" || kv.Key != "PHOTOS_ARN" {
		t.Errorf("rendered pair = %+v", kv)
	}
	if got := len(n.Rendered()); got != 2 {
		t.Errorf("Node.Rendered() has %d, want 2", got)
	}
}

func TestResolveRecordsIncomingOnTheTarget(t *testing.T) {
	defs := []parse.Definition{
		def("config", "demo", "config.yaml"),
		def("target", "photos", "photos.yaml"),
		def("consumer", "zed", "zed.yaml", conn("photos", map[string]any{"profile": "write"})),
		def("consumer", "alpha", "alpha.yaml", conn("photos", nil)),
	}
	g, ds := resolve(defs, stdKinds().lookup)
	if len(ds) != 0 {
		t.Fatalf("diagnostics: %+v", ds)
	}
	n, ok := g.Node("photos")
	if !ok || len(n.In) != 2 {
		t.Fatalf("photos node = %+v, %v", n, ok)
	}
	if n.In[0].Consumer != "alpha" || n.In[1].Consumer != "zed" || n.In[1].ConsumerKind != "consumer" {
		t.Errorf("In = %+v, want alpha then zed", n.In)
	}
	if n.In[1].Settings["profile"] != "write" || n.In[0].Settings["profile"] != "read" {
		t.Errorf("In settings = %+v", n.In)
	}
	if names := nodeNames(g); !reflect.DeepEqual(names, []string{"alpha", "photos", "zed"}) {
		t.Errorf("nodes = %v, want only connected resources, sorted", names)
	}
}

func nodeNames(g Graph) []string {
	var out []string
	for _, n := range g.Nodes() {
		out = append(out, n.Name)
	}
	return out
}

func TestResolveWithNoConnectionsIsEmpty(t *testing.T) {
	g, ds := resolve([]parse.Definition{def("config", "demo", "config.yaml"), def("target", "photos", "p.yaml")}, stdKinds().lookup)
	if len(ds) != 0 || len(g.Nodes()) != 0 {
		t.Errorf("got %d nodes, %+v", len(g.Nodes()), ds)
	}
}

func TestUnknownTargetSuggestsTheNearestName(t *testing.T) {
	defs := []parse.Definition{
		def("target", "photos", "photos.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("photo", nil)),
	}
	_, ds := resolve(defs, stdKinds().lookup)
	d := only(t, ds, diag.CodeConnectionTargetUnknown)
	if d.File != "thumb.yaml" || d.Field != "connections.photo" {
		t.Errorf("file/field = %q / %q", d.File, d.Field)
	}
	if !strings.Contains(d.Hint, `"photos"`) {
		t.Errorf("hint = %q, want the nearest name", d.Hint)
	}
}

func TestUnknownTargetWithNothingNearListsNothingMisleading(t *testing.T) {
	defs := []parse.Definition{def("consumer", "thumb", "thumb.yaml", conn("zzzzzz", nil))}
	_, ds := resolve(defs, stdKinds().lookup)
	d := only(t, ds, diag.CodeConnectionTargetUnknown)
	if strings.Contains(d.Hint, "did you mean") {
		t.Errorf("hint = %q", d.Hint)
	}
}

func TestConfigIsNotATarget(t *testing.T) {
	defs := []parse.Definition{
		def("config", "demo", "config.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("demo", nil)),
	}
	_, ds := resolve(defs, stdKinds().lookup)
	only(t, ds, diag.CodeConnectionTargetUnknown)
}

func TestTargetWithoutAnOfferNamesItsKind(t *testing.T) {
	defs := []parse.Definition{
		def("plain", "thing", "thing.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("thing", nil)),
	}
	_, ds := resolve(defs, stdKinds().lookup)
	d := only(t, ds, diag.CodeConnectionTargetNoOffer)
	if !strings.Contains(d.Summary, "plain") || d.Field != "connections.thing" {
		t.Errorf("diagnostic = %+v", d)
	}
}

func TestMissingRequiredCapabilityIsReportedBeforeEffects(t *testing.T) {
	called := 0
	k := stdKinds()
	k["consumer"] = fakeConsumer{name: "consumer", caps: []offer.Capability{offer.KeyValue}}
	k["target"] = fakeTarget{name: "target", requires: []offer.Capability{offer.Principal}, called: &called}
	defs := []parse.Definition{
		def("target", "photos", "photos.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("photos", nil)),
	}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeConnectionCapabilityMissing)
	for _, w := range []string{"principal", "consumer", "target"} {
		if !strings.Contains(d.Summary, w) {
			t.Errorf("summary %q lacks %q", d.Summary, w)
		}
	}
	if called != 0 {
		t.Errorf("Effects called %d times, want 0", called)
	}
}

func TestEffectsReceivesTheConsumersCapabilities(t *testing.T) {
	var got []offer.Capability
	k := stdKinds()
	k["target"] = fakeTarget{name: "target", gotCaps: &got}
	defs := []parse.Definition{
		def("target", "photos", "photos.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("photos", nil)),
	}
	if _, ds := resolve(defs, k.lookup); len(ds) != 0 {
		t.Fatal(ds)
	}
	if !reflect.DeepEqual(got, both) {
		t.Errorf("caps = %v", got)
	}
}

func TestInvalidSettingsNameTheFieldPathAndCollectOnePerEntry(t *testing.T) {
	defs := []parse.Definition{
		def("target", "a", "a.yaml"),
		def("target", "b", "b.yaml"),
		def("consumer", "thumb", "thumb.yaml",
			conn("a", map[string]any{"profile": "bogus", "extra": 1}),
			conn("b", map[string]any{"nope": 1})),
	}
	_, ds := resolve(defs, stdKinds().lookup)
	if len(ds) != 2 {
		t.Fatalf("got %d diagnostics, want one per entry: %+v", len(ds), ds)
	}
	if ds[0].Code != diag.CodeUnknownField || ds[0].Field != "connections.a[0].extra" || ds[0].File != "thumb.yaml" {
		t.Errorf("first = %+v", ds[0])
	}
	if ds[1].Field != "connections.b[0].nope" {
		t.Errorf("second = %+v", ds[1])
	}
}

func TestBadChoiceIsReported(t *testing.T) {
	defs := []parse.Definition{
		def("target", "a", "a.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", map[string]any{"profile": "bogus"})),
	}
	_, ds := resolve(defs, stdKinds().lookup)
	d := only(t, ds, diag.CodeFieldNotInChoices)
	if d.Field != "connections.a[0].profile" {
		t.Errorf("field = %q", d.Field)
	}
}

func TestEveryErrorIsReportedAcrossConsumersInFileOrder(t *testing.T) {
	defs := []parse.Definition{
		def("consumer", "zed", "z.yaml", conn("nowhere", nil)),
		def("consumer", "alpha", "a.yaml", conn("missing", nil), conn("gone", nil)),
	}
	_, ds := resolve(defs, stdKinds().lookup)
	if len(ds) != 3 {
		t.Fatalf("got %+v", ds)
	}
	got := []string{ds[0].File + ":" + ds[0].Field, ds[1].File + ":" + ds[1].Field, ds[2].File + ":" + ds[2].Field}
	want := []string{"a.yaml:connections.gone", "a.yaml:connections.missing", "z.yaml:connections.nowhere"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestKeyCollisionNamesBothTargets(t *testing.T) {
	k := stdKinds()
	same := func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) {
		return []offer.Effect{offer.Pair("BUCKET", offer.Literal("x"), 1)}, nil
	}
	k["target"] = fakeTarget{name: "target", effects: same}
	defs := []parse.Definition{
		def("target", "a", "a.yaml"), def("target", "b", "b.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", nil), conn("b", nil)),
	}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeConnectionKeyCollision)
	if d.File != "thumb.yaml" || !strings.Contains(d.Summary, `"a"`) || !strings.Contains(d.Summary, `"b"`) || !strings.Contains(d.Summary, "BUCKET") {
		t.Errorf("diagnostic = %+v", d)
	}
}

// Two targets clashing on several keys are one problem, not one per key.
func TestKeyCollisionIsOneDiagnosticPerPairOfTargets(t *testing.T) {
	k := stdKinds()
	k["target"] = fakeTarget{name: "target", effects: func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) {
		return []offer.Effect{offer.Pair("BUCKET_NAME", offer.Literal("x"), 1), offer.Pair("BUCKET_ARN", offer.Literal("y"), 1)}, nil
	}}
	defs := []parse.Definition{
		def("target", "a", "a.yaml"), def("target", "b", "b.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", nil), conn("b", nil)),
	}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeConnectionKeyCollision)
	if !strings.Contains(d.Summary, "BUCKET_NAME") || !strings.Contains(d.Summary, "BUCKET_ARN") {
		t.Errorf("summary %q does not list both keys", d.Summary)
	}
}

func TestARejectedKeyIsReportedWithTheTargetToRename(t *testing.T) {
	k := stdKinds()
	k["consumer"] = fakeConsumer{name: "consumer", caps: both, checkKey: func(key string) error {
		if key == "BAD_ARN" {
			return errors.New("not allowed")
		}
		return nil
	}}
	k["target"] = fakeTarget{name: "target", effects: func(target string, _ map[string]any, _ []offer.Capability) ([]offer.Effect, error) {
		return []offer.Effect{offer.Pair(strings.ToUpper(target)+"_ARN", offer.Literal("x"), 1)}, nil
	}}
	defs := []parse.Definition{
		def("target", "bad", "bad.yaml"), def("target", "good", "good.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("bad", nil), conn("good", nil)),
	}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeConnectionBadKey)
	if d.File != "thumb.yaml" || d.Field != "connections.bad" {
		t.Errorf("file/field = %q / %q", d.File, d.Field)
	}
	for _, want := range []string{`"bad"`, "BAD_ARN", "not allowed"} {
		if !strings.Contains(d.Summary, want) {
			t.Errorf("summary %q lacks %q", d.Summary, want)
		}
	}
	if !strings.Contains(d.Hint, "rename") {
		t.Errorf("hint %q does not say to rename the target", d.Hint)
	}
}

func TestUnknownTargetHintListsOnlyOfferersAndNotTheConsumer(t *testing.T) {
	defs := []parse.Definition{
		def("plain", "plainthing", "p.yaml"),
		def("target", "photos", "photos.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("zzzzzz", nil)),
	}
	_, ds := resolve(defs, stdKinds().lookup)
	d := only(t, ds, diag.CodeConnectionTargetUnknown)
	if !strings.Contains(d.Hint, "photos") || strings.Contains(d.Hint, "plainthing") || strings.Contains(d.Hint, "thumb") {
		t.Errorf("hint = %q, want only offerers (photos)", d.Hint)
	}
}

func TestInvalidEffectIsAnInternalError(t *testing.T) {
	k := stdKinds()
	k["target"] = fakeTarget{name: "target", effects: func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) {
		return []offer.Effect{{}}, nil
	}}
	defs := []parse.Definition{
		def("target", "a", "a.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", nil)),
	}
	_, ds := resolve(defs, k.lookup)
	only(t, ds, diag.CodeInternal)
}

func TestEffectNeedingAnAbsentCapabilityIsInternal(t *testing.T) {
	k := stdKinds()
	k["consumer"] = fakeConsumer{name: "consumer", caps: []offer.Capability{offer.Principal}}
	k["target"] = fakeTarget{name: "target", effects: func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) {
		return []offer.Effect{offer.Pair("K", offer.Literal("v"), 1)}, nil
	}}
	defs := []parse.Definition{
		def("target", "a", "a.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", nil)),
	}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeInternal)
	if !strings.Contains(d.Summary, "key-value") {
		t.Errorf("summary = %q", d.Summary)
	}
}

func TestEffectsErrorIsInternal(t *testing.T) {
	k := stdKinds()
	k["target"] = fakeTarget{name: "target", effects: func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) {
		return nil, errors.New("boom")
	}}
	defs := []parse.Definition{
		def("target", "a", "a.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", nil)),
	}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeInternal)
	if !strings.Contains(d.Summary, "boom") {
		t.Errorf("summary = %q", d.Summary)
	}
}

func TestEffectsAreSortedPoliciesFirstThenByContent(t *testing.T) {
	k := stdKinds()
	k["target"] = fakeTarget{name: "target", effects: func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) {
		return []offer.Effect{
			offer.Pair("B", offer.Literal("1"), 1),
			offer.Policy("Allow", []string{"s3:Put"}, []offer.Value{offer.Literal("z")}),
			offer.Pair("A", offer.Literal("1"), 1),
			offer.Policy("Allow", []string{"s3:Get"}, []offer.Value{offer.Literal("z")}),
		}, nil
	}}
	defs := []parse.Definition{
		def("target", "a", "a.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", nil)),
	}
	g, ds := resolve(defs, k.lookup)
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	n, _ := g.Node("thumb")
	var got []string
	for _, r := range n.Out[0].Rendered {
		if p, ok := r.Policy(); ok {
			got = append(got, p.Actions[0])
		} else {
			kv, _ := r.Pair()
			got = append(got, kv.Key)
		}
	}
	if want := []string{"s3:Get", "s3:Put", "A", "B"}; !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	// Raw effects are in the same order as the rendered ones.
	if p, _ := n.Out[0].Effects[0].Policy(); p.Actions[0] != "s3:Get" {
		t.Errorf("raw effects not sorted alike")
	}
}

func TestResolveIsDeterministic(t *testing.T) {
	defs := []parse.Definition{
		def("target", "b", "b.yaml"), def("target", "a", "a.yaml"),
		def("consumer", "y", "y.yaml", conn("b", nil), conn("a", nil)),
		def("consumer", "x", "x.yaml", conn("a", nil)),
	}
	first, _ := resolve(defs, stdKinds().lookup)
	for i := 0; i < 20; i++ {
		g, _ := resolve(defs, stdKinds().lookup)
		if !reflect.DeepEqual(g, first) {
			t.Fatal("graphs differ between runs")
		}
	}
	if names := nodeNames(first); !reflect.DeepEqual(names, []string{"a", "b", "x", "y"}) {
		t.Errorf("nodes = %v", names)
	}
}

func TestResolveDoesNotMutateDefinitions(t *testing.T) {
	settings := map[string]any{}
	defs := []parse.Definition{
		def("target", "a", "a.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", settings)),
	}
	resolve(defs, stdKinds().lookup)
	if len(settings) != 0 {
		t.Errorf("settings mutated: %v", settings)
	}
}

func TestResolveUsesTheRealRegistry(t *testing.T) {
	// No consumers are registered yet, so this only proves Resolve wires the
	// registry in and is quiet when there is nothing to connect.
	if g, ds := Resolve(nil); len(ds) != 0 || len(g.Nodes()) != 0 {
		t.Errorf("Resolve(nil) = %v, %v", g, ds)
	}
}

func TestErrorJoinsEveryDiagnosticAndStaysAUserError(t *testing.T) {
	if Error(nil) != nil {
		t.Fatal("Error(nil) must be nil")
	}
	err := Error([]diag.Diagnostic{
		{Code: diag.CodeConnectionTargetUnknown, File: "a.yaml", Summary: "one"},
		{Code: diag.CodeConnectionTargetUnknown, File: "b.yaml", Summary: "two"},
	})
	if err == nil || diag.ExitCode(err) != 1 {
		t.Fatalf("err = %v, exit %d", err, diag.ExitCode(err))
	}
	for _, w := range []string{"a.yaml: one", "b.yaml: two"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("%q lacks %q", err.Error(), w)
		}
	}
}

func checkKinds(check func(map[string]any, []offer.Rendered) *schema.FieldError) kinds {
	k := stdKinds()
	k["consumer"] = fakeConsumer{name: "consumer", caps: both, check: check}
	return k
}

func tooBig(summary string) *schema.FieldError {
	return &schema.FieldError{Code: diag.CodeEnvironmentTooLarge, Field: "connections", Summary: summary, Hint: "remove connections"}
}

func TestConsumerCheckReceivedSeesEverythingOnceAndItsFailureIsReported(t *testing.T) {
	var calls int
	var gotAttrs map[string]any
	var gotEffects []offer.Rendered
	k := checkKinds(func(attrs map[string]any, effects []offer.Rendered) *schema.FieldError {
		calls++
		gotAttrs, gotEffects = attrs, effects
		return tooBig("too big")
	})
	defs := []parse.Definition{
		def("target", "a", "a.yaml"), def("target", "b", "b.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", nil), conn("b", nil)),
	}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeEnvironmentTooLarge)
	if d.File != "thumb.yaml" || d.Field != "connections" || d.Summary != "too big" || d.Hint != "remove connections" {
		t.Errorf("diagnostic = %+v", d)
	}
	if calls != 1 {
		t.Fatalf("hook called %d times, want once per consumer", calls)
	}
	if gotAttrs["name"] != "thumb" {
		t.Errorf("attrs = %v", gotAttrs)
	}
	// Each of the two targets gives one policy and one pair (ARN), in target order.
	var sources []string
	var policies int
	for _, r := range gotEffects {
		if _, ok := r.Policy(); ok {
			policies++
		}
		if p, ok := r.Pair(); ok {
			sources = append(sources, p.Source)
		}
	}
	if policies != 2 || !reflect.DeepEqual(sources, []string{"a", "b"}) {
		t.Errorf("policies = %d, pair sources = %v, want 2 and [a b]", policies, sources)
	}
}

func TestNilFromCheckReceivedMeansNoDiagnostic(t *testing.T) {
	defs := []parse.Definition{def("target", "a", "a.yaml"), def("consumer", "thumb", "thumb.yaml", conn("a", nil))}
	if _, ds := resolve(defs, checkKinds(func(map[string]any, []offer.Rendered) *schema.FieldError { return nil }).lookup); len(ds) != 0 {
		t.Fatalf("%+v", ds)
	}
}

func TestACodeCheckReceivedInventsIsInternal(t *testing.T) {
	k := checkKinds(func(map[string]any, []offer.Rendered) *schema.FieldError {
		return &schema.FieldError{Code: "made-up-code", Field: "connections", Summary: "x"}
	})
	defs := []parse.Definition{def("target", "a", "a.yaml"), def("consumer", "thumb", "thumb.yaml", conn("a", nil))}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeInternal)
	if !strings.Contains(d.Summary, "made-up-code") {
		t.Errorf("summary = %q", d.Summary)
	}
}

func TestCheckReceivedIsReportedWithOtherDiagnosticsInOrder(t *testing.T) {
	k := checkKinds(func(map[string]any, []offer.Rendered) *schema.FieldError { return tooBig("big") })
	defs := []parse.Definition{
		def("target", "a", "a.yaml"),
		def("consumer", "zed", "zed.yaml", conn("a", nil)),
		def("consumer", "mid", "mid.yaml", conn("nowhere", nil)),
		def("consumer", "amy", "amy.yaml", conn("a", nil), conn("a2", nil)),
	}
	_, ds := resolve(defs, k.lookup)
	var got []string
	for _, d := range ds {
		got = append(got, d.File+" "+d.Field+" "+d.Code)
	}
	want := []string{
		"amy.yaml connections environment-too-large",
		"amy.yaml connections.a2 connection-target-unknown",
		"mid.yaml connections.nowhere connection-target-unknown",
		"zed.yaml connections environment-too-large",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("diagnostics =\n%q\nwant\n%q", got, want)
	}
}

func TestRefWithoutMaxLenIsInternalAndNeverReachesTheConsumer(t *testing.T) {
	var called bool
	k := checkKinds(func(map[string]any, []offer.Rendered) *schema.FieldError { called = true; return nil })
	k["target"] = fakeTarget{name: "target", effects: func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) {
		return []offer.Effect{offer.Pair("A_K", offer.RefTo("arn", ""), 0)}, nil
	}}
	defs := []parse.Definition{def("target", "a", "a.yaml"), def("consumer", "thumb", "thumb.yaml", conn("a", nil))}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeInternal)
	if !strings.Contains(d.Summary, "MaxLen") {
		t.Errorf("summary = %q", d.Summary)
	}
	if called {
		t.Error("the consumer's hook saw an invalid effect")
	}
}

// With the real S3 offer each bucket connection to a target with a 3-byte name
// adds two variables: "<T>_BUCKET_NAME" (len T + 12) with a value of at most
// 63 bytes, and "<T>_BUCKET_ARN" (len T + 11) with at most 83:
// (3+12+63) + (3+11+83) = 175 bytes. 4096 / 175 = 23.4, so 23 connections
// (4025 bytes) fit in a Lambda's environment and a 24th (4200) does not.
func realBuckets(n int) []parse.Definition {
	defs := []parse.Definition{def("lambda", "fn", "fn.yaml")}
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("b%02d", i)
		defs = append(defs, def("s3-bucket", name, name+".yaml"))
		defs[0].Connections = append(defs[0].Connections, conn(name, nil))
	}
	return defs
}

func TestRealS3BucketsFitTwentyThreeLambdaConnections(t *testing.T) {
	k := kinds{"lambda": lambda.New(), "s3-bucket": s3bucket.New(), "config": bare{"config"}}
	if _, ds := resolve(realBuckets(23), k.lookup); len(ds) != 0 {
		t.Fatalf("23 buckets (4025 bytes) should fit in 4096: %+v", ds)
	}
	_, ds := resolve(realBuckets(24), k.lookup)
	d := only(t, ds, diag.CodeEnvironmentTooLarge)
	if d.File != "fn.yaml" || d.Field != "connections" || !strings.Contains(d.Summary, "4200") || !strings.Contains(d.Summary, "4096") {
		t.Errorf("diagnostic = %+v", d)
	}
}
