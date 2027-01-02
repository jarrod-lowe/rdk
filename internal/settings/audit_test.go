package settings

import (
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func auditPolicy(file string, attrs m) parse.Definition {
	return parse.Definition{Kind: "policy/audit", Name: file, File: file, Attrs: attrs}
}

// sharedAudit is a source with one policy/audit.
func sharedAudit(attrs m) parse.Definition {
	p := auditPolicy("rdk-fetched/house-rules/audit.yaml", attrs)
	p.Name, p.From = "audit", parse.Source{Name: "house-rules", Version: "v1.2.0"}
	return parse.Definition{Kind: "external-policies", Name: "house-rules", File: "house.yaml", Attrs: m{}, Shared: []parse.Definition{p}}
}

// auditPlace is a policy with one place, which is its default.
func auditPlace(name, address string) m {
	return m{"places": m{name: m{"address": m{"default": address}}}, "defaults": m{"place": m{"default": name}}}
}

func TestAuditWithoutAPolicy(t *testing.T) {
	table, ds := Resolve([]parse.Definition{env("dev", "dev"), env("prod", "prod")})
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	for typ, unanswered := range map[string]string{"dev": "continue", "stage": "continue", "prod": "stop"} {
		a := table.Audit(typ)
		if len(a.Address) != 0 || len(a.Wait) != 1 || a.Wait[0] != (Value{Value: 120}) || len(a.Unanswered) != 1 || a.Unanswered[0] != (Value{Value: unanswered}) {
			t.Errorf("%s: %+v", typ, a)
		}
	}
}

// The repository's own comes before a shared one, for each setting and type by itself.
func TestTheOrderOfAuditPolicies(t *testing.T) {
	const ours, theirs = "https://ours.example/rdk", "https://theirs.example/rdk"
	shared := auditPlace("compliance", theirs)
	shared["wait_seconds"], shared["when_unanswered"] = m{"default": 300}, m{"default": "stop"}
	own := auditPolicy("own.yaml", m{"places": m{"team": m{"address": m{"default": ours}}}, "defaults": m{"place": m{"dev": "team"}}, "when_unanswered": m{"prod": "continue"}})
	table, ds := Resolve([]parse.Definition{env("dev", "dev"), env("prod", "prod"), sharedAudit(shared), own})
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	dev, prod := table.Audit("dev"), table.Audit("prod")
	if len(dev.Address) != 2 || dev.Address[0].Value != ours || dev.Address[1].Value != theirs || dev.Wait[0].Value != 300 || dev.Unanswered[0].Value != "stop" {
		t.Errorf("dev: %+v", dev)
	}
	if len(prod.Address) != 1 || prod.Address[0].Value != theirs || prod.Address[0].Source.ChosenShared.Policy != "house-rules/audit" || prod.Unanswered[0].Value != "continue" || len(prod.Unanswered) != 3 {
		t.Errorf("prod: %+v", prod)
	}
	if v, ok := dev.InPlaceOfShared(); !ok || v.Value != theirs {
		t.Errorf("dev goes to another place than the shared one: %+v, %v", v, ok)
	}
	if v, ok := prod.InPlaceOfShared(); ok {
		t.Errorf("prod: %+v", v)
	}

	// The same place, chosen by the repository too, is not another.
	same := auditPolicy("own.yaml", m{"defaults": m{"place": m{"default": "compliance"}}})
	table, ds = Resolve([]parse.Definition{env("dev", "dev"), sharedAudit(shared), same})
	if _, ok := table.Audit("dev").InPlaceOfShared(); ok || len(ds) > 0 {
		t.Errorf("%+v %+v", table.Audit("dev"), ds)
	}
}

func TestAnAuditPolicyThatIsWrong(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod", "prod")}
	for name, tt := range map[string]struct {
		attrs       m
		code, field string
	}{
		"no such place":          {m{"defaults": m{"place": m{"default": "x"}}}, diag.CodePolicyEntryUnknown, "defaults.place.default"},
		"a type with no value":   {m{"places": m{"x": m{"address": m{"dev": "https://a.example"}}}}, diag.CodePolicyEntryIncomplete, "places.x.address"},
		"not a type":             {m{"wait_seconds": m{"qa": 20}}, diag.CodePolicyTypeUnknown, "wait_seconds.qa"},
		"not a type, unanswered": {m{"when_unanswered": m{"qa": "stop"}}, diag.CodePolicyTypeUnknown, "when_unanswered.qa"},
	} {
		_, ds := Resolve(append(slices.Clone(envs), auditPolicy("a.yaml", tt.attrs)))
		if len(ds) != 1 || ds[0].Code != tt.code || ds[0].Field != tt.field {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}
