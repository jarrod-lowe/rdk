package connect

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// fakeConsumer receives whatever capabilities a test gives it.
type fakeConsumer struct {
	name     string
	caps     []offer.Capability
	checkKey func(string) error                                                       // nil accepts every key
	check    func(attrs map[string]any, effects []offer.Rendered) []schema.FieldError // nil: accepts everything
	envs     *[]naming.Environment
}

func (f fakeConsumer) Name() string                     { return f.name }
func (f fakeConsumer) Schema() schema.Kind              { return schema.Kind{Name: f.name} }
func (f fakeConsumer) Capabilities() []offer.Capability { return f.caps }
func (f fakeConsumer) CheckReceived(attrs map[string]any, effects []offer.Rendered, envs []naming.Environment) []schema.FieldError {
	if f.envs != nil {
		*f.envs = envs
	}
	if f.check == nil {
		return nil
	}
	return f.check(attrs, effects)
}
func (f fakeConsumer) DeliveredKey(_, key string) string { return key }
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
func (f fakeTarget) Edge(_, _ map[string]any) offer.Edge {
	return offer.Edge{Type: "fake", Description: "uses", Data: offer.DataToTarget, Carries: offer.CarriesData}
}
func (f fakeTarget) Effects(target string, _, settings map[string]any, _ []string, caps []offer.Capability) ([]offer.Effect, error) {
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
		out = append(out, offer.Pair(strings.ToUpper(target)+"_ARN", offer.RefTo("arn", ""), offer.AtMost(76)))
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

// choosy is a consumer of one kind of target, that is nothing without one.
type choosy struct{ fakeConsumer }

func (choosy) TargetKinds() []string { return []string{"target"} }
func (choosy) NeedsConnection()      {}

func TestAConsumerOfOneKindOfTarget(t *testing.T) {
	k := stdKinds()
	k["choosy"] = choosy{fakeConsumer{name: "choosy", caps: both}}
	k["other"] = fakeTarget{name: "other", requires: []offer.Capability{offer.Principal}}
	photos, box := def("target", "photos", "photos.yaml"), def("other", "box", "box.yaml")
	if _, ds := resolve([]parse.Definition{def("choosy", "c", "c.yaml", conn("photos", nil)), photos, box}, k.lookup); len(ds) > 0 {
		t.Error(ds)
	}
	_, ds := resolve([]parse.Definition{def("choosy", "c", "c.yaml", conn("box", nil)), photos, box}, k.lookup)
	d := only(t, ds, diag.CodeConnectionTargetRefused)
	if d.File != "c.yaml" || d.Field != "connections.box" || !strings.Contains(d.Summary, `(kind "other")`) || !strings.HasSuffix(d.Hint, "connections: photos") {
		t.Errorf("%+v", d)
	}
	_, ds = resolve([]parse.Definition{def("choosy", "c", "c.yaml"), photos, box}, k.lookup)
	if d = only(t, ds, diag.CodeConnectionMissing); d.File != "c.yaml" || d.Field != "connections" || !strings.HasSuffix(d.Hint, "connections: photos") {
		t.Errorf("%+v", d)
	}
	if _, ds = resolve([]parse.Definition{def("choosy", "c", "c.yaml")}, k.lookup); strings.Contains(only(t, ds, diag.CodeConnectionMissing).Hint, ";") {
		t.Error(ds)
	}
}

// picky is a target that looks at each connection with its own definition.
type picky struct{ fakeTarget }

func (picky) CheckConnection(target string, attrs, settings map[string]any, _ []offer.Capability) *schema.FieldError {
	if settings["profile"] == "read" {
		return nil
	}
	return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: "profile", Summary: fmt.Sprintf("is not for %s, %v", target, attrs["name"]), Hint: "use read"}
}

func TestATargetCanRefuseAConnection(t *testing.T) {
	k, called := stdKinds(), 0
	k["target"] = picky{fakeTarget{name: "target", called: &called}}
	at := def("target", "photos", "photos.yaml")
	_, ds := resolve([]parse.Definition{def("consumer", "fn", "fn.yaml", conn("photos", map[string]any{"profile": "write"})), at}, k.lookup)
	d := only(t, ds, diag.CodeFieldBadFormat)
	if d.File != "fn.yaml" || d.Field != "connections.photos[0].profile" || !strings.HasSuffix(d.Summary, `.profile" is not for photos, photos`) || d.Hint != "use read" || called != 0 {
		t.Errorf("%+v, called %d", d, called)
	}
	if _, ds := resolve([]parse.Definition{def("consumer", "fn", "fn.yaml", conn("photos", nil)), at}, k.lookup); len(ds) > 0 {
		t.Error(ds)
	}
}

// linked is a consumer whose kind looks at all of its connections together.
type linked struct {
	fakeConsumer
	code string
	seen *[]emit.Connected
}

func (l linked) CheckLinks(links []emit.Connected) *schema.FieldError {
	if *l.seen = links; l.code == "" {
		return nil
	}
	return &schema.FieldError{Code: l.code, Field: "connections.photos", Summary: "not together", Hint: "do not"}
}

func TestAConsumerSeesItsConnectionsTogether(t *testing.T) {
	photos, good := def("target", "photos", "photos.yaml"), def("consumer", "fn", "fn.yaml", conn("photos", nil))
	for name, tt := range map[string]struct {
		code, want string
		c          parse.Definition
		asked      bool
	}{
		"right":           {"", "", good, true},
		"wrong":           {diag.CodeConnectionNoCalls, diag.CodeConnectionNoCalls, good, true},
		"no code of ours": {"made-up", diag.CodeInternal, good, true},
		"wrong already":   {diag.CodeConnectionNoCalls, diag.CodeConnectionTargetUnknown, def("consumer", "fn", "fn.yaml", conn("nothing-like-it", nil)), false},
	} {
		k, seen := stdKinds(), []emit.Connected(nil)
		k["consumer"] = linked{k["consumer"].(fakeConsumer), tt.code, &seen}
		_, ds := resolve([]parse.Definition{photos, tt.c}, k.lookup)
		if tt.want == "" && len(ds) > 0 {
			t.Errorf("%s: %+v", name, ds)
		} else if tt.want != "" {
			only(t, ds, tt.want)
		}
		if (len(seen) == 1 && seen[0].Target == "photos" && seen[0].Kind == "target") != tt.asked {
			t.Errorf("%s: it saw %+v", name, seen)
		}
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
		return []offer.Effect{offer.Pair("BUCKET", offer.Literal("x"), offer.UnknownLength())}, nil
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
		return []offer.Effect{offer.Pair("BUCKET_NAME", offer.Literal("x"), offer.UnknownLength()), offer.Pair("BUCKET_ARN", offer.Literal("y"), offer.UnknownLength())}, nil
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
		return []offer.Effect{offer.Pair(strings.ToUpper(target)+"_ARN", offer.Literal("x"), offer.UnknownLength())}, nil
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
		return []offer.Effect{offer.Pair("K", offer.Literal("v"), offer.UnknownLength())}, nil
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
			offer.Pair("B", offer.Literal("1"), offer.UnknownLength()),
			offer.Policy("Allow", []string{"s3:Put"}, []offer.Value{offer.Literal("z")}),
			offer.Pair("A", offer.Literal("1"), offer.UnknownLength()),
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
	if g, ds := Resolve(nil, Names{}); len(ds) != 0 || len(g.Nodes()) != 0 {
		t.Errorf("Resolve(nil, Names{}) = %v, %v", g, ds)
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

func checkKinds(check func(map[string]any, []offer.Rendered) []schema.FieldError) kinds {
	k := stdKinds()
	k["consumer"] = fakeConsumer{name: "consumer", caps: both, check: check}
	return k
}

func tooBig(summary string) []schema.FieldError {
	return []schema.FieldError{{Code: diag.CodeEnvironmentTooLarge, Field: "connections", Summary: summary, Hint: "remove connections"}}
}

func TestConsumerCheckReceivedSeesEverythingOnceAndItsFailureIsReported(t *testing.T) {
	var calls int
	var gotAttrs map[string]any
	var gotEffects []offer.Rendered
	k := checkKinds(func(attrs map[string]any, effects []offer.Rendered) []schema.FieldError {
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
	if _, ds := resolve(defs, checkKinds(func(map[string]any, []offer.Rendered) []schema.FieldError { return nil }).lookup); len(ds) != 0 {
		t.Fatalf("%+v", ds)
	}
}

func TestACodeCheckReceivedInventsIsInternal(t *testing.T) {
	k := checkKinds(func(map[string]any, []offer.Rendered) []schema.FieldError {
		return []schema.FieldError{{Code: "made-up-code", Field: "connections", Summary: "x"}}
	})
	defs := []parse.Definition{def("target", "a", "a.yaml"), def("consumer", "thumb", "thumb.yaml", conn("a", nil))}
	_, ds := resolve(defs, k.lookup)
	d := only(t, ds, diag.CodeInternal)
	if !strings.Contains(d.Summary, "made-up-code") {
		t.Errorf("summary = %q", d.Summary)
	}
}

func TestCheckReceivedIsReportedWithOtherDiagnosticsInOrder(t *testing.T) {
	k := checkKinds(func(map[string]any, []offer.Rendered) []schema.FieldError { return tooBig("big") })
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
		"mid.yaml connections environment-too-large", // every consumer is asked, even one whose connections all failed
		"mid.yaml connections.nowhere connection-target-unknown",
		"zed.yaml connections environment-too-large",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("diagnostics =\n%q\nwant\n%q", got, want)
	}
}

func TestAReferenceWithAnUnknownLengthIsValidAndReachesTheConsumer(t *testing.T) {
	var got []offer.Rendered
	k := checkKinds(func(_ map[string]any, e []offer.Rendered) []schema.FieldError { got = e; return nil })
	k["target"] = fakeTarget{name: "target", effects: func(string, map[string]any, []offer.Capability) ([]offer.Effect, error) {
		return []offer.Effect{offer.Pair("A_K", offer.RefTo("arn", ""), offer.UnknownLength())}, nil
	}}
	defs := []parse.Definition{def("target", "a", "a.yaml"), def("consumer", "thumb", "thumb.yaml", conn("a", nil))}
	if _, ds := resolve(defs, k.lookup); len(ds) != 0 {
		t.Fatalf("%+v", ds)
	}
	if len(got) != 1 {
		t.Fatalf("consumer saw %d effects, want 1", len(got))
	}
}

func TestCheckReceivedIsCalledForEveryConsumerEvenWithoutConnections(t *testing.T) {
	var seen []string
	k := checkKinds(func(attrs map[string]any, e []offer.Rendered) []schema.FieldError {
		seen = append(seen, fmt.Sprintf("%v:%d", attrs["name"], len(e)))
		return nil
	})
	defs := []parse.Definition{
		def("consumer", "bare", "bare.yaml"),
		def("target", "a", "a.yaml"),
		def("consumer", "thumb", "thumb.yaml", conn("a", nil)),
		def("plain", "other", "other.yaml"), // not a consumer: never asked
	}
	_, ds := resolve(defs, k.lookup)
	if len(ds) != 0 {
		t.Fatalf("%+v", ds)
	}
	if want := []string{"bare:0", "thumb:2"}; !reflect.DeepEqual(seen, want) {
		t.Errorf("hook calls = %v, want %v", seen, want)
	}
}

func TestCheckReceivedGetsEveryEnvironment(t *testing.T) {
	var got []naming.Environment
	k := stdKinds()
	k["consumer"] = fakeConsumer{name: "consumer", caps: both, envs: &got}
	env := func(name, typ string) parse.Definition {
		return parse.Definition{Kind: "environment", Name: name, File: name + ".yaml", Attrs: map[string]any{"name": name, "type": typ}}
	}
	if _, ds := resolve([]parse.Definition{env("test", "dev"), def("consumer", "bare", "bare.yaml"), env("live", "prod")}, k.lookup); len(ds) != 0 {
		t.Fatalf("%+v", ds)
	}
	if want := []naming.Environment{{Name: "live", Type: "prod"}, {Name: "test", Type: "dev"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestAConsumerWithNoConnectionsCanStillBeFaulted(t *testing.T) {
	k := checkKinds(func(map[string]any, []offer.Rendered) []schema.FieldError { return tooBig("own variables too big") })
	_, ds := resolve([]parse.Definition{def("consumer", "bare", "bare.yaml")}, k.lookup)
	d := only(t, ds, diag.CodeEnvironmentTooLarge)
	if d.File != "bare.yaml" {
		t.Errorf("file = %q", d.File)
	}
}

func TestWarningsFromTheConsumerAreSplitFromErrors(t *testing.T) {
	k := checkKinds(func(map[string]any, []offer.Rendered) []schema.FieldError {
		return []schema.FieldError{{Code: diag.CodeEnvironmentSizeUnchecked, Field: "connections", Summary: "cannot tell", Hint: "h"}}
	})
	defs := []parse.Definition{def("target", "a", "a.yaml"), def("consumer", "thumb", "thumb.yaml", conn("a", nil)), def("consumer", "bad", "bad.yaml", conn("nowhere", nil))}
	_, ds := resolve(defs, k.lookup)
	errs, warns := Split(ds)
	if len(errs) != 1 || errs[0].Code != diag.CodeConnectionTargetUnknown {
		t.Errorf("errors = %+v", errs)
	}
	// Both consumers are asked, so both warn; each warning is on its own file.
	if len(warns) != 2 || warns[0].File != "bad.yaml" || warns[1].File != "thumb.yaml" || warns[1].Code != diag.CodeEnvironmentSizeUnchecked {
		t.Errorf("warnings = %+v", warns)
	}
	if err := Error(ds); err == nil || strings.Contains(err.Error(), "cannot tell") {
		t.Errorf("Error must carry the errors only, got %v", err)
	}
	if err := Error(warns); err != nil {
		t.Errorf("warnings alone are not an error: %v", err)
	}
}

// With the real S3 offer and the default policy, a bucket connection to a
// target with an n-byte name, in a project of 4 bytes and environments dev and
// stage, gives two variables. A bucket in the global namespace is named
// <project>-<env>-<name>-<12 digit account>, so n+22 bytes in dev and n+24 in
// stage:
//
//	<T>_BUCKET_NAME: key n+12, value n+22 to n+24
//	<T>_BUCKET_ARN:  key n+11, value (13+n+22) to (20+n+24)
//
// For n=3 one connection takes 15+25 + 14+38 = 92 bytes at least and
// 15+27 + 14+47 = 103 at most. A Lambda's environment is 4096 bytes: 39
// connections surely fit (39*103 = 4017); the 40th could push it over (40*103
// = 4120, though 40*92 = 3680 would fit), and from 45 connections it surely
// exceeds it (45*92 = 4140; 44*92 = 4048 still fits at the least). For n=20 it
// is 32+42 + 31+55 = 160 to 32+44 + 31+64 = 171: 23 fit (23*171 = 3933), 24
// could exceed (4104) and 26 will (26*160 = 4160; 25*160 = 4000 could still
// fit).
//
// An account-local bucket (the default) also ends in its region, of 9 to 14
// characters, and "-an": n+35 bytes in dev in the shortest region, to n+42 in
// stage in the longest. For n=3 one connection then takes 15+38 + 14+51 = 118
// to 15+45 + 14+65 = 139: 29 fit (4031), 30 could exceed (4170) and 35 will
// (35*118 = 4130; 34*118 = 4012). For n=20 it is 186 to 207: 19 fit (3933), 20
// could exceed (4140) and 23 will (4278; 22*186 = 4092).
//
// rdk's own variables take 84 to 91 bytes of each, so the real limits below come a little sooner.
func realBuckets(n int, name func(i int) string) []parse.Definition {
	defs := []parse.Definition{def("lambda", "fn", "fn.yaml")}
	for i := 1; i <= n; i++ {
		b := name(i)
		defs = append(defs, def("s3-bucket", b, b+".yaml"))
		defs[0].Connections = append(defs[0].Connections, conn(b, nil))
	}
	return defs
}

func shortName(i int) string { return "b" + fmt.Sprintf("%02s", strconv.FormatInt(int64(i), 36)) } // 3 bytes
func longName(i int) string  { return fmt.Sprintf("bucket-name-%08d", i) }                         // 20 bytes

func realKinds() kinds {
	return kinds{"lambda": lambda.New(), "s3-bucket": s3bucket.New(), "config": bare{"config"}}
}

// realNames asks the default policy for every s3-bucket's name in the
// environments, as apply does, so the lengths under test are the real ones.
func realNames(t *testing.T, defs []parse.Definition, envs ...string) Names {
	t.Helper()
	var table naming.Table
	namer := naming.Default{}.NewNamer()
	for _, e := range envs {
		env := naming.Environment{Name: e, Type: "dev", Account: "123456789012", Region: "ap-southeast-2"}
		for _, d := range defs {
			if d.Kind != "s3-bucket" {
				continue
			}
			needs, err := s3bucket.New().NameNeeds(d.Attrs, env)
			if err != nil {
				t.Fatal(err)
			}
			name, err := namer.Name(naming.NameRequest{
				Data:      naming.NameData{Project: "demo", Environment: env, Resource: d.Name},
				Shape:     needs[0].PolicyShape(),
				Namespace: needs[0].Namespace,
				Tag:       needs[0].Label,
			})
			if err != nil {
				t.Fatalf("%s in %s: %v", d.Name, e, err)
			}
			table.Set(e, d.Name, naming.Item{Input: "name", Label: "bucket", Name: name + needs[0].Suffix})
		}
	}
	return Names{Table: table, Environments: envs}
}

func TestRealS3BucketsAgainstTheLambdaQuota(t *testing.T) {
	cases := []struct {
		name    string
		n       int
		names   func(int) string
		wantErr string // "", "could" or "will"
		local   bool
	}{
		{"28 short account-local names fit", 28, shortName, "", true},
		{"29 short account-local names could exceed", 29, shortName, "could", true},
		{"34 short account-local names could exceed", 34, shortName, "could", true},
		{"35 short account-local names will exceed", 35, shortName, "will", true},
		{"19 long account-local names fit", 19, longName, "", true},
		{"20 long account-local names could exceed", 20, longName, "could", true},
		{"21 long account-local names could exceed", 21, longName, "could", true},
		{"22 long account-local names will exceed", 22, longName, "will", true},
		{"38 short names fit", 38, shortName, "", false},
		{"39 short names could exceed", 39, shortName, "could", false},
		{"43 short names could exceed", 43, shortName, "could", false},
		{"44 short names will exceed", 44, shortName, "will", false},
		{"23 long names fit", 23, longName, "", false},
		{"24 long names could exceed", 24, longName, "could", false},
		{"25 long names could exceed", 25, longName, "could", false},
		{"26 long names will exceed", 26, longName, "will", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defs := realBuckets(c.n, c.names)
			for i, d := range defs {
				if d.Kind == "s3-bucket" {
					defs[i].Attrs = map[string]any{"name": d.Name, "account_local": c.local}
				}
			}
			_, ds := ResolveWith(defs, realKinds().lookup, realNames(t, defs, "dev", "stage"))
			if c.wantErr == "" {
				if len(ds) != 0 {
					t.Fatalf("should fit: %+v", ds)
				}
				return
			}
			d := only(t, ds, diag.CodeEnvironmentTooLarge)
			if d.File != "fn.yaml" || d.Field != "connections" || !strings.Contains(d.Summary, c.wantErr+" exceed") {
				t.Errorf("diagnostic = %+v", d)
			}
		})
	}
}

// With no environment there is no physical name to measure, so the check says
// it cannot be sure (a warning), if there are enough for it to matter.
func TestRealS3BucketsWithoutEnvironmentsWarn(t *testing.T) {
	if _, ds := ResolveWith(realBuckets(2, shortName), realKinds().lookup, Names{}); len(ds) != 0 {
		t.Errorf("two buckets: %+v", ds)
	}
	_, ds := ResolveWith(realBuckets(4, shortName), realKinds().lookup, Names{})
	d := only(t, ds, diag.CodeEnvironmentSizeUnchecked)
	if !diag.IsWarning(d.Code) {
		t.Errorf("%s is not a warning", d.Code)
	}
}

// realNamesExcept is realNames without the named buckets: their naming failed.
func realNamesExcept(t *testing.T, defs []parse.Definition, skip string, envs ...string) Names {
	t.Helper()
	var kept []parse.Definition
	for _, d := range defs {
		if d.Name != skip {
			kept = append(kept, d)
		}
	}
	return realNames(t, kept, envs...)
}

// A target whose naming failed has names it cannot know, so its lengths have
// no maximum; that is the naming error's doing and already reported, so the
// size check does not add a warning for it.
func TestAnUnnamedTargetAddsNoSizeWarning(t *testing.T) {
	defs := realBuckets(3, shortName)
	n := realNamesExcept(t, defs, "b03", "dev", "stage")
	if _, ds := ResolveWith(defs, realKinds().lookup, n); len(ds) != 0 {
		t.Fatalf("diagnostics = %+v, want none", ds)
	}
}

// The lower bound still holds: an unnamed target contributes at least the
// shortest name S3 allows, so the "will exceed" error survives it.
func TestAnUnnamedTargetKeepsTheWillExceedError(t *testing.T) {
	defs := realBuckets(60, shortName)
	n := realNamesExcept(t, defs, "b03", "dev", "stage")
	_, ds := ResolveWith(defs, realKinds().lookup, n)
	d := only(t, ds, diag.CodeEnvironmentTooLarge)
	if !strings.Contains(d.Summary, "will exceed") {
		t.Errorf("diagnostic = %+v", d)
	}
}

// A missing name in one consumer's targets says nothing about another
// consumer: the warning is held back only where a target is unnamed.
func TestTheWarningIsHeldBackOnlyForConsumersWithUnnamedTargets(t *testing.T) {
	defs := realBuckets(2, shortName)
	other := def("lambda", "other", "other.yaml", conn("b01", nil))
	defs = append(defs, other)
	n := realNamesExcept(t, defs, "b02", "dev")
	_, ds := ResolveWith(defs, realKinds().lookup, n)
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v: fn has an unnamed target and other has none, and other's names are all known", ds)
	}
}
