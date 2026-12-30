package offer

import (
	"reflect"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func TestCapabilityClosedSet(t *testing.T) {
	for _, c := range []Capability{Principal, KeyValue} {
		if err := c.Valid(); err != nil {
			t.Errorf("%q: %v", c, err)
		}
	}
	for _, c := range []Capability{"", "network"} {
		if err := c.Valid(); err == nil {
			t.Errorf("%q: want error", c)
		}
	}
}

func TestValueExactlyOneForm(t *testing.T) {
	if err := Literal("x").Valid(); err != nil {
		t.Errorf("literal: %v", err)
	}
	if err := RefTo("arn", "/*").Valid(); err != nil {
		t.Errorf("ref: %v", err)
	}
	if err := (Value{}).Valid(); err == nil {
		t.Error("zero Value: want error")
	}
	if err := RefTo("", "/*").Valid(); err == nil {
		t.Error("ref without output: want error")
	}
}

func TestValueRender(t *testing.T) {
	fn := func(output, suffix string) string { return "${module.t." + output + "}" + suffix }
	if got := Literal("x").Render(fn); got != "x" {
		t.Errorf("literal = %q", got)
	}
	if got := RefTo("arn", "/*").Render(fn); got != "${module.t.arn}/*" {
		t.Errorf("ref = %q", got)
	}
}

func TestEffectExactlyOneMember(t *testing.T) {
	p := Policy("Allow", []string{"s3:GetObject"}, []Value{RefTo("arn", "/*")})
	if err := p.Valid(); err != nil {
		t.Errorf("policy: %v", err)
	}
	if p.Needs() != Principal {
		t.Errorf("policy needs %q", p.Needs())
	}
	kv := Pair("K", RefTo("name", ""), Exactly(63))
	if err := kv.Valid(); err != nil {
		t.Errorf("pair: %v", err)
	}
	if kv.Needs() != KeyValue {
		t.Errorf("pair needs %q", kv.Needs())
	}
	if err := (Effect{}).Valid(); err == nil {
		t.Error("zero Effect: want error")
	}
	both := Effect{policy: p.policy, pair: kv.pair}
	if err := both.Valid(); err == nil {
		t.Error("both members set: want error")
	}
}

func TestEffectRejectsBadContents(t *testing.T) {
	cases := map[string]Effect{
		"no actions":    Policy("Allow", nil, []Value{Literal("*")}),
		"no resources":  Policy("Allow", []string{"a:B"}, nil),
		"bad effect":    Policy("Maybe", []string{"a:B"}, []Value{Literal("*")}),
		"zero resource": Policy("Allow", []string{"a:B"}, []Value{{}}),
		"empty key":     Pair("", Literal("v"), UnknownLength()),
		"zero value":    Pair("K", Value{}, UnknownLength()),
		"negative min":  Pair("K", RefTo("arn", ""), AtLeast(-1)),
		"min above max": Pair("K", RefTo("arn", ""), Between(5, 4)),
	}
	for name, e := range cases {
		if err := e.Valid(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestRenderEffect(t *testing.T) {
	fn := func(output, suffix string) string { return "${module.t." + output + "}" + suffix }
	r, err := Policy("Allow", []string{"s3:GetObject"}, []Value{RefTo("arn", "/*")}).Render(fn)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := r.Policy()
	if !ok || p.Resources[0] != "${module.t.arn}/*" || p.Actions[0] != "s3:GetObject" || p.Effect != "Allow" {
		t.Errorf("rendered policy = %+v ok=%v", p, ok)
	}
	if _, ok := r.Pair(); ok {
		t.Error("rendered policy also has a pair")
	}
	r, err = Pair("K", RefTo("name", ""), Exactly(63)).Render(fn)
	if err != nil {
		t.Fatal(err)
	}
	kv, ok := r.Pair()
	if !ok || kv.Key != "K" || kv.Value != "${module.t.name}" || kv.ValueLength != Exactly(63) {
		t.Errorf("rendered pair = %+v ok=%v", kv, ok)
	}
	if _, err := (Effect{}).Render(fn); err == nil {
		t.Error("rendering a zero Effect: want error")
	}
	if err := (Rendered{}).Valid(); err == nil {
		t.Error("zero Rendered: want error")
	}
}

func TestOfferValidate(t *testing.T) {
	ok := schema.Field{Name: "profile", Description: "d", Example: "e"}
	if err := (Offer{Description: "x", Settings: []schema.Field{ok}}).Validate(); err != nil {
		t.Errorf("good offer: %v", err)
	}
	bad := map[string]Offer{
		"no offer description": {Settings: []schema.Field{ok}},
		"no description":       {Description: "x", Settings: []schema.Field{{Name: "a", Example: "e"}}},
		"no example":           {Description: "x", Settings: []schema.Field{{Name: "a", Description: "d"}}},
		"duplicate":            {Description: "x", Settings: []schema.Field{ok, ok}},
	}
	for name, o := range bad {
		if err := o.Validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestOfferRequires(t *testing.T) {
	ok := schema.Field{Name: "profile", Description: "d", Example: "e"}
	good := Offer{Description: "x", Requires: []Capability{Principal}, Settings: []schema.Field{ok}}
	if err := good.Validate(); err != nil {
		t.Errorf("good: %v", err)
	}
	bad := map[string][]Capability{
		"invalid":   {"network"},
		"duplicate": {Principal, Principal},
	}
	for name, req := range bad {
		o := Offer{Description: "x", Requires: req, Settings: []schema.Field{ok}}
		if err := o.Validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestHas(t *testing.T) {
	caps := []Capability{Principal}
	if !Has(caps, Principal) {
		t.Error("Has(Principal) = false")
	}
	if Has(caps, KeyValue) {
		t.Error("Has(KeyValue) = true")
	}
	if Has(nil, Principal) {
		t.Error("Has(nil) = true")
	}
}

func TestOfferRejectsRequiredWithDefault(t *testing.T) {
	o := Offer{Description: "d", Settings: []schema.Field{{Name: "a", Description: "d", Example: "e", Required: true, Default: "x"}}}
	if err := o.Validate(); err == nil {
		t.Error("required setting with a default: want error")
	}
}

func TestEffectCopiesCallerSlices(t *testing.T) {
	actions := []string{"s3:GetObject"}
	res := []Value{Literal("a")}
	e := Policy("Allow", actions, res)
	actions[0], res[0] = "changed", Literal("changed")
	p, _ := e.Policy()
	if p.Actions[0] != "s3:GetObject" || p.Resources[0] != Literal("a") {
		t.Errorf("constructor aliased its inputs: %#v", p)
	}
	p.Actions[0], p.Resources[0] = "changed", Literal("changed")
	again, _ := e.Policy()
	if again.Actions[0] != "s3:GetObject" || again.Resources[0] != Literal("a") {
		t.Errorf("accessor aliased the effect: %#v", again)
	}
}

func TestRenderedCopiesSlices(t *testing.T) {
	e := Policy("Allow", []string{"a"}, []Value{Literal("r")})
	r, err := e.Render(func(o, s string) string { return o + s })
	if err != nil {
		t.Fatal(err)
	}
	p, _ := r.Policy()
	p.Actions[0], p.Resources[0] = "changed", "changed"
	again, _ := r.Policy()
	if again.Actions[0] != "a" || again.Resources[0] != "r" {
		t.Errorf("rendered accessor aliased: %#v", again)
	}
}

func TestLengthBoundsAreNumbersOrUnknown(t *testing.T) {
	cases := []struct {
		name         string
		l            Length
		min, max     int
		minOK, maxOK bool
	}{
		{"exactly", Exactly(5), 5, 5, true, true},
		{"between", Between(2, 9), 2, 9, true, true},
		{"at most", AtMost(9), 0, 9, false, true},
		{"at least", AtLeast(2), 2, 0, true, false},
		{"unknown", UnknownLength(), 0, 0, false, false},
		{"zero", Length{}, 0, 0, false, false},
	}
	for _, c := range cases {
		if err := c.l.Valid(); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if n, ok := c.l.Min(); n != c.min || ok != c.minOK {
			t.Errorf("%s: Min = %d, %v", c.name, n, ok)
		}
		if n, ok := c.l.Max(); n != c.max || ok != c.maxOK {
			t.Errorf("%s: Max = %d, %v", c.name, n, ok)
		}
	}
	for name, l := range map[string]Length{"negative": Exactly(-1), "negative max": AtMost(-2), "inverted": Between(3, 2)} {
		if l.Valid() == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestUnknownLengthIsAValidAnswerForAReference(t *testing.T) {
	if err := Pair("K", RefTo("arn", ""), UnknownLength()).Valid(); err != nil {
		t.Errorf("unknown length: %v", err)
	}
}

func TestEnvironmentSizeAddsKeysAndKnownBounds(t *testing.T) {
	pairs := []RenderedPair{
		{Key: "KEY", ValueLength: Between(2, 10), Source: "a"},
		{Key: "K2", ValueLength: Exactly(4), Source: "b"},
	}
	got := EnvironmentSize(pairs)
	if got.Min != 3+2+2+4 || got.Max != 3+10+2+4 || !got.MaxKnown || len(got.Unknown) != 0 {
		t.Errorf("size = %+v", got)
	}
	if z := EnvironmentSize(nil); z.Min != 0 || z.Max != 0 || !z.MaxKnown {
		t.Errorf("empty = %+v", z)
	}
}

func TestEnvironmentSizeUnknownMaxIsNamedAndUnknownMinCountsZero(t *testing.T) {
	pairs := []RenderedPair{
		{Key: "KEY", ValueLength: AtLeast(5), Source: "zed"},
		{Key: "K2", ValueLength: UnknownLength(), Source: "amy"},
		{Key: "K3", ValueLength: UnknownLength(), Source: "amy"},
		{Key: "K4", ValueLength: AtMost(7)}, // no source: named by key if unknown
		{Key: "K5", ValueLength: UnknownLength()},
	}
	got := EnvironmentSize(pairs)
	if got.MaxKnown {
		t.Error("MaxKnown with unknown maxima")
	}
	if want := 3 + 5 + 2 + 2 + 2 + 2; got.Min != want {
		t.Errorf("Min = %d, want %d", got.Min, want)
	}
	if want := []string{"K5", "amy", "zed"}; !reflect.DeepEqual(got.Unknown, want) {
		t.Errorf("Unknown = %v, want %v", got.Unknown, want)
	}
}

func TestRenderGivesALiteralItsOwnLengthWhateverWasDeclared(t *testing.T) {
	r, err := Pair("K", Literal("hello"), Between(1, 99)).Render(func(string, string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := r.Pair(); p.ValueLength != Exactly(5) {
		t.Errorf("literal length = %+v, want exactly 5", p.ValueLength)
	}
	ref, _ := Pair("K", RefTo("name", ""), AtMost(63)).Render(func(string, string) string { return "${x}" })
	if p, _ := ref.Pair(); p.ValueLength != AtMost(63) {
		t.Errorf("ref length = %+v", p.ValueLength)
	}
}

func TestKnownAt(t *testing.T) {
	if got := Literal("x").KnownAt(); got != GenerateTime {
		t.Errorf("literal: %v", got)
	}
	if got := RefTo("arn", "").KnownAt(); got != DeployTime {
		t.Errorf("ref: %v", got)
	}
	if got := (Value{}).KnownAt(); got != PhaseUnknown {
		t.Errorf("zero value: %v", got)
	}
	if GenerateTime == DeployTime || DeployTime == RunTime {
		t.Error("phases must differ")
	}
}

func TestWithSourceMarksAPairAndLeavesAPolicyAlone(t *testing.T) {
	r, _ := Pair("K", Literal("v"), UnknownLength()).Render(func(string, string) string { return "" })
	if p, _ := r.WithSource("photos").Pair(); p.Source != "photos" {
		t.Errorf("Source = %q", p.Source)
	}
	if p, _ := r.Pair(); p.Source != "" {
		t.Error("WithSource mutated the original")
	}
	pol, _ := Policy("Allow", []string{"a"}, []Value{Literal("r")}).Render(func(string, string) string { return "" })
	if got, ok := pol.WithSource("x").Policy(); !ok || got.Effect != "Allow" {
		t.Errorf("policy lost: %+v", got)
	}
}

// A condition goes with its statement, and not one that is only half there: IAM would
// take that as no condition, or refuse the policy when it is deployed.
func TestAPolicyKeepsItsCondition(t *testing.T) {
	with := func(c ...perm.Operator) Effect {
		return PolicyWith(IdentityPolicy{Effect: "Allow", Actions: []string{"a"}, Resources: []Value{Literal("r")}, Condition: c})
	}
	good := perm.Operator{Name: "Null", Keys: []perm.Key{{Name: "k", Values: []string{"false"}}}}
	r, err := with(good).Render(func(string, string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := r.Policy(); !reflect.DeepEqual(p.Condition, []perm.Operator{good}) {
		t.Errorf("%+v", p)
	}
	for name, bad := range map[string]perm.Operator{
		"no operator": {Keys: good.Keys},
		"no key":      {Name: "Null"},
		"no value":    {Name: "Null", Keys: []perm.Key{{Name: "k"}}},
	} {
		if with(bad).Valid() == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestADomainNeedsItsCapabilityAndEachValue(t *testing.T) {
	ref := func(output, suffix string) string { return "${module.main." + output + "}" + suffix }
	e := DomainEffect(Domain{Name: RefTo("names", ""), Proof: RefTo("proved", ""), Sites: RefTo("sites", "")})
	if e.Needs() != DomainName || DomainName.Valid() != nil {
		t.Errorf("it needs %q", e.Needs())
	}
	r, err := e.Render(ref)
	if err != nil || r.Valid() != nil {
		t.Fatal(err)
	}
	if d, ok := r.WithSource("main").Domain(); !ok || d != (RenderedDomain{"${module.main.names}", "${module.main.proved}", "${module.main.sites}"}) {
		t.Errorf("%+v", d)
	}
	if _, ok := r.Pair(); ok {
		t.Error("it is a pair too")
	}
	for name, d := range map[string]Domain{"no name": {Proof: RefTo("proved", ""), Sites: RefTo("sites", "")}, "no proof": {Name: RefTo("names", ""), Sites: RefTo("sites", "")},
		"nothing to wait for": {Name: RefTo("names", ""), Proof: RefTo("proved", "")}} {
		if DomainEffect(d).Valid() == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, ok := Pair("K", Literal("v"), UnknownLength()).Domain(); ok {
		t.Error("a pair is a domain")
	}
}

// A value that has the project's name in it is as long as that makes it, once the name is known.
func TestALengthWithTheProjectsName(t *testing.T) {
	for name, tt := range map[string]struct {
		length             Length
		min, max           int
		minKnown, maxKnown bool
	}{
		"exact":      {Exactly(10).PlusProject(2), 18, 18, true, true},
		"a range":    {Between(1, 10).PlusProject(1), 5, 14, true, true},
		"no maximum": {AtLeast(3).PlusProject(1), 7, 0, true, false},
		"no minimum": {AtMost(3).PlusProject(1), 0, 7, false, true},
		"none in it": {Exactly(10), 10, 10, true, true},
	} {
		r, err := Pair("k", RefTo("o", ""), tt.length).Render(func(output, _ string) string { return output })
		if err != nil {
			t.Fatal(err)
		}
		before, _ := r.Pair()
		r = r.WithProject("demo")
		p, _ := r.Pair()
		least, minKnown := p.ValueLength.Min()
		most, maxKnown := p.ValueLength.Max()
		if least != tt.min || most != tt.max || minKnown != tt.minKnown || maxKnown != tt.maxKnown {
			t.Errorf("%s: %+v", name, p.ValueLength)
		}
		if again, _ := r.WithProject("demo").Pair(); again != p {
			t.Errorf("%s: the name counts twice: %+v", name, again)
		}
		if before.ValueLength != tt.length {
			t.Errorf("%s: it changed what it was made from", name)
		}
	}
}
