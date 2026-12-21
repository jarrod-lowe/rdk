package kind

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// offerProblems reports every documentation gap in the offers of kinds that
// implement Offerer (DD-13). Kinds that do not are skipped.
func offerProblems(kinds []Kind) []string {
	var out []string
	for _, k := range kinds {
		o, ok := k.(Offerer)
		if !ok {
			continue
		}
		if err := o.Offer().Validate(); err != nil {
			out = append(out, k.Name()+": "+err.Error())
		}
	}
	return out
}

func TestRegisteredOffersAreDocumented(t *testing.T) {
	for _, p := range offerProblems(All()) {
		t.Error(p)
	}
}

// fakeOfferer proves the check above can fail: it passes vacuously while no
// real kind offers anything.
type fakeOfferer struct {
	name  string
	offer offer.Offer
}

func (f fakeOfferer) Name() string        { return f.name }
func (f fakeOfferer) Schema() schema.Kind { return schema.Kind{Name: f.name} }
func (f fakeOfferer) Offer() offer.Offer  { return f.offer }
func (f fakeOfferer) Effects(string, map[string]any, map[string]any, []offer.Capability) ([]offer.Effect, error) {
	return nil, nil
}

func TestOfferProblemsDetectsGaps(t *testing.T) {
	good := schema.Field{Name: "profile", Description: "d", Example: "e"}
	cases := map[string]offer.Offer{
		"no example":     {Description: "x", Settings: []schema.Field{{Name: "a", Description: "d"}}},
		"no description": {Description: "x", Settings: []schema.Field{{Name: "a", Example: "e"}}},
		"bad requires":   {Description: "x", Requires: []offer.Capability{"nope"}},
		"duplicate name": {Description: "x", Settings: []schema.Field{good, good}},
	}
	for name, o := range cases {
		if got := offerProblems([]Kind{fakeOfferer{"fake", o}}); len(got) != 1 {
			t.Errorf("%s: problems = %v, want exactly one", name, got)
		}
	}
	if got := offerProblems([]Kind{fakeOfferer{"fake", offer.Offer{Description: "x", Settings: []schema.Field{good}}}}); len(got) != 0 {
		t.Errorf("good offer: problems = %v", got)
	}
	// A kind that does not offer is not checked.
	if got := offerProblems([]Kind{named("plain")}); len(got) != 0 {
		t.Errorf("non-offerer: problems = %v", got)
	}
}

type fakeConsumer struct{ named }

func (fakeConsumer) Capabilities() []offer.Capability { return []offer.Capability{offer.Principal} }
func (fakeConsumer) KeyValueLimit() int               { return 0 }
func (fakeConsumer) ConnectionInputs([]offer.Rendered) (map[string]any, error) {
	return nil, nil
}

func TestInterfacesAreOptional(t *testing.T) {
	var k Kind = fakeOfferer{}
	if _, ok := k.(Offerer); !ok {
		t.Error("fakeOfferer should be an Offerer")
	}
	var c Kind = fakeConsumer{named("c")}
	if _, ok := c.(Consumer); !ok {
		t.Error("fakeConsumer should be a Consumer")
	}
	for _, name := range []string{"config", "s3-bucket"} {
		k, _ := Lookup(name)
		if _, ok := k.(Offerer); ok {
			t.Errorf("%s must not be an Offerer yet", name)
		}
		if _, ok := k.(Consumer); ok {
			t.Errorf("%s must not be a Consumer", name)
		}
	}
}
