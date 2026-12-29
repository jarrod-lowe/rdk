package externaladdresses_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/externaladdresses"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func parsed(t *testing.T, addresses string) (map[string]any, error) {
	t.Helper()
	m := repofs.NewMem()
	for name, text := range map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/entry.yaml":  "kind: external-addresses\nname: entry\ndescription: d\nproject: core\n" + addresses,
	} {
		if err := m.Seed(name, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	defs, _, err := parse.Dir(m, "rdk")
	for _, d := range defs {
		if d.Name == "entry" {
			return d.Attrs, err
		}
	}
	return nil, err
}

func TestWantedIsSorted(t *testing.T) {
	attrs, err := parsed(t, "addresses:\n  login: [issuer]\n  api: [url, arn]\n")
	if err != nil {
		t.Fatal(err)
	}
	k := externaladdresses.New()
	want := offer.Wanted{Project: "core", Values: []offer.WantedValue{{Address: "api", Value: "arn"}, {Address: "api", Value: "url"}, {Address: "login", Value: "issuer"}}}
	if got := k.Wanted(attrs); !reflect.DeepEqual(got, want) {
		t.Errorf("wanted = %+v", got)
	}
	if facts := k.CatalogueItem(attrs); len(facts) != 3 || facts[1].Name != "Address api" || facts[1].Value != "arn, url" || facts[2].Value != "issuer" {
		t.Errorf("facts = %+v", facts)
	}
	effects, err := k.Effects("entry", attrs, nil, nil, []offer.Capability{offer.Principal, offer.KeyValue})
	if err != nil || len(effects) != 3 {
		t.Fatalf("effects = %+v, %v", effects, err)
	}
	for _, e := range effects { // it gives addresses, and never a permission
		if _, ok := e.Pair(); !ok {
			t.Errorf("effect %+v", e)
		}
	}
}

func TestBadDefinitionsAreRefused(t *testing.T) {
	for name, c := range map[string]struct{ addresses, want string }{
		"none":             {"", "missing-field"},
		"empty":            {"addresses: {}\n", "empty-field"},
		"no values":        {"addresses: { api: [] }\n", "empty-field"},
		"a value twice":    {"addresses: { api: [url, url] }\n", "list-duplicate"},
		"not a list":       {"addresses: { api: url }\n", "field-not-list"},
		"a bad value":      {"addresses: { api: [endpoint_url] }\n", "field-bad-format"},
		"a bad address":    {"addresses: { theAPI: [url] }\n", "field-bad-format"},
		"two for one name": {"addresses: { api-v1: [url], api: [v1-url] }\n", "address-variable-clash"},
	} {
		_, err := parsed(t, c.addresses)
		var de *diag.Error
		if !errors.As(err, &de) || de.Diagnostic.Code != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
}
