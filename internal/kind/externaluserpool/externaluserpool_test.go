package externaluserpool_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/externaluserpool"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func parsed(t *testing.T, fields string) (map[string]any, error) {
	t.Helper()
	m := repofs.NewMem()
	for name, text := range map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/people.yaml": "kind: external-user-pool\nname: people\ndescription: d\n" + fields,
	} {
		if err := m.Seed(name, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	defs, _, err := parse.Dir(m, "rdk")
	for _, d := range defs {
		if d.Name == "people" {
			return d.Attrs, err
		}
	}
	return nil, err
}

// What it reads is what the connections name: each login once, and nothing that is no name.
func TestItReadsTheLoginsThatAreUsed(t *testing.T) {
	attrs, err := parsed(t, "project: acme-core\naddress: login\n")
	if err != nil {
		t.Fatal(err)
	}
	k := externaluserpool.New()
	if got := k.Wanted(attrs); !reflect.DeepEqual(got, offer.Wanted{Project: "acme-core", Address: "login"}) {
		t.Errorf("without a connection: %+v", got)
	}
	named := func(login any) map[string]any { return map[string]any{"test_login": login} }
	used := k.WithUses(attrs, []map[string]any{named("web"), named("admin"), named("web"), named("No Name"), named(3), named(strings.Repeat("a", 200)), {}})
	if _, changed := attrs["test_logins"]; changed {
		t.Error("the attributes were modified")
	}
	want := offer.Wanted{Project: "acme-core", Address: "login", Values: []offer.WantedValue{{Address: "login", Value: "admin-test-login"}, {Address: "login", Value: "web-test-login"}}}
	if got := k.Wanted(used); !reflect.DeepEqual(got, want) {
		t.Errorf("wanted = %+v", got)
	}
	for _, c := range []struct {
		attrs map[string]any
		want  []string
	}{{attrs, []string{}}, {used, []string{"admin", "web"}}} {
		if got, err := k.ModuleCall(c.attrs); err != nil || !reflect.DeepEqual(got, map[string]any{"project": "acme-core", "address": "login", "test_logins": c.want}) {
			t.Errorf("%v, %v", got, err)
		}
	}
	if facts := k.CatalogueItem(used); len(facts) != 3 || facts[2].Value != "admin, web" {
		t.Errorf("%+v", facts)
	}
}

// Whoever has a login of another project's gets the same as from a pool here, and no more.
func TestALoginIsAsThatOfAUserPool(t *testing.T) {
	settings := map[string]any{"test_login": "web"}
	k := externaluserpool.New()
	theirs, err := k.Effects("people", nil, settings, nil, nil)
	if err != nil || len(theirs) != 2 {
		t.Fatalf("%+v, %v", theirs, err)
	}
	policy, _ := theirs[0].Policy()
	arn, _, _ := policy.Resources[0].Ref()
	if policy.Effect != "Allow" || len(policy.Resources) != 1 || arn != `test_logins_arn["web"]` || !reflect.DeepEqual(policy.Actions, userpool.SecretActions) {
		t.Errorf("%+v", policy)
	}
	pair, _ := theirs[1].Pair()
	if how, _, _ := pair.Value.Ref(); pair.Key != userpool.LoginValue("web") || how != `test_logins["web"]` {
		t.Errorf("%+v", pair)
	}
	if fe := k.CheckConnection("people", nil, settings, nil); fe == nil || fe.Code != diag.CodeInternal {
		t.Errorf("a login that nobody looked for: %+v", fe)
	}
}

func TestBadDefinitionsAreRefused(t *testing.T) {
	for name, c := range map[string]struct{ fields, code string }{
		"no project":     {"address: login\n", diag.CodeMissingField},
		"no address":     {"project: acme-core\n", diag.CodeMissingField},
		"a bad address":  {"project: acme-core\naddress: The_Login\n", diag.CodeFieldBadFormat},
		"its own logins": {"project: acme-core\naddress: login\ntest_logins: [web]\n", diag.CodeUnknownField},
	} {
		_, err := parsed(t, c.fields)
		var de *diag.Error
		if !errors.As(err, &de) || de.Code != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
}
