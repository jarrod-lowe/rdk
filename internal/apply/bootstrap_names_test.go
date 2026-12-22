package apply

import (
	"errors"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func TestNameTableNamesRdksOwnRolesAndStackInEveryEnvironment(t *testing.T) {
	defs := defsOf(t, map[string]string{
		"rdk/dev.yaml": envYAML("dev", "development", "123456789012"), "rdk/prod.yaml": envYAML("prod", "production", "210987654321"),
	})
	tb, ds := NameTable(defs, naming.Default{})
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	for k, want := range map[string]string{
		"dev/" + bootstrap.InputPlanRole:   "demo-dev-rdk-plan",
		"dev/" + bootstrap.InputApplyRole:  "demo-dev-rdk-apply",
		"dev/" + bootstrap.InputStack:      "demo-dev-rdk-bootstrap",
		"prod/" + bootstrap.InputPlanRole:  "demo-prod-rdk-plan",
		"prod/" + bootstrap.InputApplyRole: "demo-prod-rdk-apply",
		"prod/" + bootstrap.InputStack:     "demo-prod-rdk-bootstrap",
	} {
		env, input, _ := strings.Cut(k, "/")
		if got, _ := tb.Get(env, bootstrap.Resource, input); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	labels := []string{"plan role", "apply role", "bootstrap stack"}
	for i, it := range tb.Names("dev", bootstrap.Resource) {
		if it.Label != labels[i] {
			t.Errorf("label %d = %q, want %q", i, it.Label, labels[i])
		}
	}
}

func TestAResourceNamedLikeTheRolePlanRoleClashes(t *testing.T) {
	// A Lambda called rdk-plan has the execution role demo-dev-rdk-plan, which
	// is also the plan role of environment dev, in the same IAM namespace.
	defs := defsOf(t, map[string]string{
		"rdk/dev.yaml":      envYAML("dev", "development", "123456789012"),
		"rdk/rdk-plan.yaml": "kind: lambda\nname: rdk-plan\ndescription: x\ninput: { type: In }\noutput: { type: Out }\n",
	})
	_, ds := NameTable(defs, naming.Default{})
	if got := codes(ds); len(got) != 1 || got[0] != diag.CodeNameClash {
		t.Fatalf("diagnostics = %+v", ds)
	}
	d := ds[0]
	if d.File != "rdk-plan.yaml" {
		t.Errorf("reported against %q; the author's file is the one to fix", d.File)
	}
	for _, w := range []string{"plan role that rdk deploys with", "execution role", `"rdk-plan"`, "demo-dev-rdk-plan"} {
		if !strings.Contains(d.Summary, w) {
			t.Errorf("summary %q lacks %q", d.Summary, w)
		}
	}
}

func TestADefinitionNamedRdkIsRefusedByParse(t *testing.T) {
	_, _, err := parse.Dir(repoOf(t, map[string]string{"rdk/rdk.yaml": bucketYAMLNamed(bootstrap.Resource)}), DefsDir)
	var de *diag.Error
	if !errors.As(err, &de) || de.Code != diag.CodeReservedName {
		t.Fatalf("err = %v, want %s: parse's reserved name must stay the one bootstrap names its pseudo-resource", err, diag.CodeReservedName)
	}
}

func TestARdkNameThePolicyCannotMakeIsReportedWithoutAResourceHint(t *testing.T) {
	p := fakePolicy{rdk: true, name: func(req naming.NameRequest) (string, error) {
		if req.Data.Resource == bootstrap.Resource {
			return "", errors.New("no way")
		}
		return "ok-" + req.Data.Resource, nil
	}}
	defs := defsOf(t, map[string]string{"rdk/dev.yaml": envYAML("dev", "development", "123456789012")})
	_, ds := NameTable(defs, p)
	if len(ds) != 3 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	for _, d := range ds {
		if d.Code != diag.CodeNameNotPossible || d.File != "config.yaml" || !strings.Contains(d.Hint, "project name or the environment name") || strings.Contains(d.Hint, `"rdk"`) {
			t.Errorf("diagnostic = %+v", d)
		}
	}
}

// cfgPrefix is a config with the given state prefix, project acme.
func cfgPrefix(prefix string) string {
	return "kind: config\nname: acme\nrepository: acme-org/acme\nstate: { prefix: " + prefix + " }\n"
}

func TestAStatePrefixEqualToARolesStackNameIsTheUsersClash(t *testing.T) {
	// Project acme, environment dev: the roles stack is acme-dev-rdk-bootstrap.
	// The account stack is named by the prefix; same account and region, so the
	// same CloudFormation stack.
	defs := defsOf(t, map[string]string{
		"rdk/config.yaml": cfgPrefix("acme-dev-rdk-bootstrap"),
		"rdk/dev.yaml":    envYAML("dev", "development", "123456789012"),
	})
	_, ds := NameTable(defs, naming.Default{})
	if got := codes(ds); len(got) != 1 || got[0] != diag.CodeNameClash {
		t.Fatalf("diagnostics = %+v", ds)
	}
	d := ds[0]
	if d.File != "config.yaml" {
		t.Errorf("file = %q, want config.yaml", d.File)
	}
	for _, w := range []string{"the account stack (state.prefix)", "bootstrap stack", `"acme-dev-rdk-bootstrap"`, "dev"} {
		if !strings.Contains(d.Summary, w) {
			t.Errorf("summary %q lacks %q", d.Summary, w)
		}
	}
}

func TestAStatePrefixClashesOnlyInTheRegionOfTheStackItClashesWith(t *testing.T) {
	// The roles stack of dev is in ap-southeast-2; the account stack there
	// clashes. In us-east-1 the account stack has the same name but no roles
	// stack of that name beside it: no clash.
	us := strings.Replace(envYAML("virgin", "stage", "123456789012"), "ap-southeast-2", "us-east-1", 1)
	defs := defsOf(t, map[string]string{
		"rdk/config.yaml": cfgPrefix("acme-dev-rdk-bootstrap"),
		"rdk/dev.yaml":    envYAML("dev", "development", "123456789012"),
		"rdk/virgin.yaml": us,
	})
	_, ds := NameTable(defs, naming.Default{})
	if got := codes(ds); len(got) != 1 || got[0] != diag.CodeNameClash {
		t.Fatalf("diagnostics = %+v", ds)
	}
	if !strings.Contains(ds[0].Summary, "ap-southeast-2") || strings.Contains(ds[0].Summary, "us-east-1") {
		t.Errorf("summary %q should name only ap-southeast-2", ds[0].Summary)
	}
	// Only the other region: nothing clashes.
	defs = defsOf(t, map[string]string{
		"rdk/config.yaml": cfgPrefix("acme-dev-rdk-bootstrap"),
		"rdk/virgin.yaml": strings.Replace(envYAML("dev2", "development", "123456789012"), "ap-southeast-2", "us-east-1", 1),
	})
	if _, ds := NameTable(defs, naming.Default{}); len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
}

func TestAFixedNameClashesWithAnotherFixedNameOnlyPerAccountRegion(t *testing.T) {
	// Two environments in one account and region share one account stack:
	// it is named once, so it cannot clash with itself.
	defs := defsOf(t, map[string]string{
		"rdk/dev.yaml":   envYAML("dev", "development", "123456789012"),
		"rdk/stage.yaml": envYAML("stage", "stage", "123456789012"),
	})
	if _, ds := NameTable(defs, naming.Default{}); len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
}
