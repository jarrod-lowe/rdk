package publishedaddresses_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/publishedaddresses"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func parsed(t *testing.T, addresses string) (map[string]any, error) {
	t.Helper()
	m := repofs.NewMem()
	for name, text := range map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/entry.yaml":  "kind: published-addresses\nname: entry\ndescription: d\n" + addresses,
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

func TestPublicationsAreSorted(t *testing.T) {
	attrs, err := parsed(t, "addresses:\n  raw-email: { target: mail, values: { url: endpoint_url, arn: function_arn } }\n  api: { target: api }\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []offer.Publication{{Address: "api", Target: "api"}, {Address: "raw-email", Target: "mail", Values: map[string]string{"arn": "function_arn", "url": "endpoint_url"}}}
	if got := publishedaddresses.New().Publications(attrs); !reflect.DeepEqual(got, want) {
		t.Errorf("publications = %+v", got)
	}
	facts := publishedaddresses.New().CatalogueItem(attrs)
	if len(facts) != 2 || facts[1].Name != "Address raw-email" || facts[1].Value != "of mail, with arn, url" {
		t.Errorf("facts = %+v", facts)
	}
}

func TestBadDefinitionsAreRefused(t *testing.T) {
	for name, c := range map[string]struct{ addresses, want string }{
		"none":               {"", "missing-field"},
		"empty":              {"addresses: {}\n", "empty-field"},
		"no target":          {"addresses:\n  api: { values: { url: x } }\n", "missing-field"},
		"a name with a case": {"addresses:\n  rawEmail: { target: mail }\n", "field-bad-format"},
		"an underscore":      {"addresses:\n  a: { target: mail, values: { endpoint_url: x } }\n", "field-bad-format"},
		"two dashes":         {"addresses:\n  a--b: { target: mail }\n", "field-bad-format"},
		"a ref":              {"addresses:\n  a: { target: mail, values: { url: mail.endpoint_url } }\n", "field-bad-format"},
	} {
		_, err := parsed(t, c.addresses)
		var de *diag.Error
		if !errors.As(err, &de) || de.Diagnostic.Code != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
}
