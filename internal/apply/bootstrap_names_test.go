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
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"), "rdk/prod.yaml": envYAML("prod", "prod", "workloads-prod"),
	})
	tb, ds := NameTable(defs, naming.Default{})
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	for k, want := range map[string]string{
		"dev/" + bootstrap.InputPlanRole:             "demo-dev-rdk-plan",
		"dev/" + bootstrap.InputApplyRole:            "demo-dev-rdk-apply",
		"dev/" + bootstrap.InputStack:                "demo-dev-rdk-bootstrap",
		"dev/" + bootstrap.InputBoundary:             "demo-dev-rdk-boundary",
		"dev/" + bootstrap.InputRead:                 "demo-dev-rdk-read",
		"dev/" + bootstrap.InputDeploy:               "demo-dev-rdk-deploy",
		"dev/" + bootstrap.InputWeb:                  "demo-dev-rdk-web",
		"dev/" + bootstrap.InputEvents:               "demo-dev-rdk-events",
		"dev/" + bootstrap.InputSettings:             "demo-dev-rdk-settings",
		"dev/" + bootstrap.InputServices:             "demo-dev-rdk-services",
		"dev/" + bootstrap.InputRolePath:             "/rdk/demo/dev/",
		"prod/" + bootstrap.InputRolePath:            "/rdk/demo/prod/",
		"dev/" + bootstrap.InputParameterPath:        "/demo/dev/",
		"dev/" + bootstrap.InputPublishedPath:        "/published/dev/",
		"dev/" + bootstrap.InputProjectPublishedPath: "/published/dev/demo/",
		"prod/" + bootstrap.InputPlanRole:            "demo-prod-rdk-plan",
		"prod/" + bootstrap.InputApplyRole:           "demo-prod-rdk-apply",
		"prod/" + bootstrap.InputStack:               "demo-prod-rdk-bootstrap",
	} {
		env, input, _ := strings.Cut(k, "/")
		if got, _ := tb.Get(env, bootstrap.Resource, input); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	labels := []string{"plan role", "apply role", "permissions boundary", "read policy", "deploy policy", "web policy", "events policy", "settings policy", "services policy", "bootstrap stack", "path of the roles it deploys", "path of its SSM parameters",
		"path of the addresses that projects publish for each other", "path of the addresses that it publishes"}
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
		"rdk/dev.yaml":      envYAML("dev", "dev", "workloads-dev"),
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
	defs := defsOf(t, map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev")})
	_, ds := NameTable(defs, p)
	if len(ds) != 10 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	for _, d := range ds {
		if d.Code != diag.CodeNameNotPossible || d.File != "config.yaml" || !strings.Contains(d.Hint, "project name or the environment name") || strings.Contains(d.Hint, `"rdk"`) {
			t.Errorf("diagnostic = %+v", d)
		}
	}
}
