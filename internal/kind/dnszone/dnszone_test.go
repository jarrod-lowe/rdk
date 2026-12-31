package dnszone

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/offer"
)

func TestAConnectionGivesTheNameThatItAsksFor(t *testing.T) {
	k := New()
	if o := k.Offer(); o.Several || len(o.Requires) != 1 || o.Requires[0] != offer.DomainName {
		t.Errorf("a zone gives one name, to what can have one: %+v", o)
	}
	effects, err := k.Effects("main", nil, map[string]any{"name": "login"}, nil, []offer.Capability{offer.DomainName})
	if err != nil || len(effects) != 1 {
		t.Fatalf("%v, %v", effects, err)
	}
	r, err := effects[0].Render(func(output, suffix string) string { return output + suffix })
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := r.Domain(); d.Name != `names["login"]` || d.Proof != `proved["login"]` || d.Sites != "sites" {
		t.Errorf("%+v", d)
	}
	if inputs, err := k.ModuleCall(map[string]any{"name": "main", "description": "d"}); err != nil || len(inputs) != 0 {
		t.Errorf("a definition says nothing of the zone itself: %v, %v", inputs, err)
	}
}
