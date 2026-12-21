package offer

import (
	"testing"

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
	kv := Pair("K", RefTo("name", ""), 63)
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
		"empty key":     Pair("", Literal("v"), 0),
		"zero value":    Pair("K", Value{}, 0),
		"ref no maxlen": Pair("K", RefTo("arn", ""), 0),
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
	r, err = Pair("K", RefTo("name", ""), 63).Render(fn)
	if err != nil {
		t.Fatal(err)
	}
	kv, ok := r.Pair()
	if !ok || kv.Key != "K" || kv.Value != "${module.t.name}" || kv.MaxLen != 63 {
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
