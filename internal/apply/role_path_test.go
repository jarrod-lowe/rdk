package apply

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
)

// teamPolicy is the default policy but for its paths and the names of its policies.
type teamPolicy struct{}

func (teamPolicy) NewNamer() naming.Namer { return teamNamer{naming.Default{}.NewNamer()} }

type teamNamer struct{ naming.Namer }

func (teamNamer) RolePath(project string, env naming.Environment) (string, error) {
	return "/Teams/blue/" + env.Type + "." + env.Name + "/" + project + "/", nil
}

func (teamNamer) ParameterPath(project string, env naming.Environment) (string, error) {
	return "/Teams/values/" + env.Name + "/" + project + "/", nil
}

func (n teamNamer) Name(req naming.NameRequest) (string, error) {
	if req.Data.Resource == bootstrap.Resource && req.Data.Qualifier == "boundary" {
		return "limits-of-" + req.Data.Environment.Name, nil
	}
	if req.Data.Resource == bootstrap.Resource && req.Data.Qualifier == "read" {
		return "reads-of-" + req.Data.Environment.Name, nil
	}
	if req.Data.Resource == bootstrap.Resource && req.Data.Qualifier == "deploy" {
		return "deploys-of-" + req.Data.Environment.Name, nil
	}
	if req.Data.Resource == bootstrap.Resource && req.Data.Qualifier == "web" {
		return "sites-of-" + req.Data.Environment.Name, nil
	}
	if req.Data.Resource == bootstrap.Resource && req.Data.Qualifier == "events" {
		return "events-of-" + req.Data.Environment.Name, nil
	}
	if req.Data.Resource == bootstrap.Resource && req.Data.Qualifier == "settings" {
		return "settings-of-" + req.Data.Environment.Name, nil
	}
	if req.Data.Resource == bootstrap.Resource && req.Data.Qualifier == "services" {
		return "services-of-" + req.Data.Environment.Name, nil
	}
	return n.Namer.Name(req)
}

// The naming policy decides the path of every role, and everything takes it from
// there: with another policy, all of the generated tree has that one's, and none
// of it has the default's.
func TestThePolicysRolePathReachesEverything(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaYAML, "rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"),
		"rdk/prod.yaml": envYAML("prod", "prod", "workloads-prod"), "go.mod": goModText,
	})
	if _, err := run(m, Options{Version: "v"}, connect.Resolve, teamPolicy{}, defaultOutside()); err != nil {
		t.Fatal(err)
	}
	const dev, prod = "/Teams/blue/dev.dev/demo/", "/Teams/blue/prod.prod/demo/"
	for file, want := range map[string][]string{
		"rdk-managed/terraform/environments/dev.tfvars.json":    {`"path": "` + dev + `"`, `"parameter_path": "/Teams/values/dev/demo/"`, `"boundary": "limits-of-dev"`},
		"rdk-managed/terraform/environments/prod.tfvars.json":   {`"path": "` + prod + `"`, `"boundary": "limits-of-prod"`},
		"rdk-managed/deployments/github.com/acme-org/demo.json": {`"RolePath": "` + dev + `"`, `"RolePath": "` + prod + `"`, `"BoundaryPolicyName": "limits-of-dev"`, `"ReadPolicyName": "reads-of-dev"`, `"DeployPolicyName": "deploys-of-dev"`, `"WebPolicyName": "sites-of-dev"`, `"EventsPolicyName": "events-of-dev"`, `"SettingsPolicyName": "settings-of-dev"`, `"ServicesPolicyName": "services-of-dev"`, `"ParameterPath": "/Teams/values/dev/demo/"`},
		"rdk-managed/pipeline/environments.json":                {`"role_path": "` + dev + `"`, `"role_path": "` + prod + `"`, `"role_boundary": "limits-of-prod"`, `"parameter_path": "/Teams/values/prod/demo/"`},
		"rdk-managed/bootstrap/workloads-dev/bootstrap.sh":      {`"path":"` + dev + `"`, `"boundary":"limits-of-dev"`, `"read":"reads-of-dev"`, `"deploy":"deploys-of-dev"`, `"web":"sites-of-dev"`, `"events":"events-of-dev"`, `"settings":"settings-of-dev"`, `"services":"services-of-dev"`, `"parameters":"/Teams/values/dev/demo/"`},
		"rdk-managed/bootstrap/workloads-dev/README.md":         {"`" + dev + "`", "`limits-of-dev`", "`reads-of-dev`", "`deploys-of-dev`", "`sites-of-dev`", "`events-of-dev`", "`settings-of-dev`", "`services-of-dev`", "`/Teams/values/dev/demo/`"},
		"rdk-managed/README.md":                                 {"`" + dev + "`", "`" + prod + "`", "`/Teams/values/dev/demo/`"},
	} {
		b, ok := m.Files()[file]
		if !ok {
			t.Errorf("no %s", file)
			continue
		}
		for _, w := range want {
			if !strings.Contains(string(b), w) {
				t.Errorf("%s lacks %s", file, w)
			}
		}
	}
	for file, b := range m.Files() {
		for _, not := range []string{"/rdk/demo", "/rdk/${", "-rdk-boundary", "-rdk-read", "-rdk-deploy", "-rdk-web", "-rdk-events", "-rdk-settings", "-rdk-services"} {
			if strings.HasPrefix(file, "rdk-managed/") && strings.Contains(string(b), not) {
				t.Errorf("%s has %s, which the default policy would give", file, not)
			}
		}
	}
}

// Permissions are built on the path, so rdk checks what the policy returns.
func TestABadRolePathIsRefused(t *testing.T) {
	defs := defsOf(t, map[string]string{
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"), "rdk/prod.yaml": envYAML("prod", "prod", "workloads-prod"),
	})
	path := func(f func(project, env string) string) func(string, naming.Environment) (string, error) {
		return func(p string, e naming.Environment) (string, error) { return f(p, e.Name), nil }
	}
	for name, c := range map[string]struct {
		path func(string, naming.Environment) (string, error)
		code string
		want []string
	}{
		"malformed":                    {path(func(p, e string) string { return p + "/" + e }), diag.CodeInternal, []string{"bad IAM role path", "begin and end"}},
		"every role":                   {path(func(p, e string) string { return "/" }), diag.CodeInternal, []string{"every role in the account"}},
		"a wildcard":                   {path(func(p, e string) string { return "/" + p + "/" + e + "*/" }), diag.CodeInternal, []string{"only letters"}},
		"one for two environments":     {path(func(p, e string) string { return "/x/" + p + "/" }), diag.CodeInternal, []string{`"dev"`, `"prod"`, "one holds the other"}},
		"one environment's in another": {path(func(p, e string) string { return "/x/" + p + "/" + strings.TrimPrefix(e+"/", "dev/") }), diag.CodeInternal, []string{"one holds the other"}},
		"the same for every project":   {path(func(p, e string) string { return "/x/" + e + "/" }), diag.CodeInternal, []string{"another project overlap"}},
		"another project's inside it": {path(func(p, e string) string {
			return strings.TrimSuffix("/x/"+e+"/"+strings.TrimPrefix(p, "demo"), "/") + "/"
		}), diag.CodeInternal, []string{"another project overlap"}},
		"none": {func(string, naming.Environment) (string, error) { return "", errors.New("no way") }, diag.CodeNameNotPossible, []string{"IAM path", "no way"}},
	} {
		t.Run(name, func(t *testing.T) {
			tb, ds := NameTable(defs, fakePolicy{name: constName("x"), path: c.path})
			if len(ds) == 0 {
				t.Fatalf("accepted; dev has %v", tb.Names("dev", bootstrap.Resource))
			}
			for _, d := range ds {
				if d.Code != c.code || d.File != "config.yaml" {
					t.Errorf("diagnostic = %+v", d)
				}
			}
			for _, w := range c.want {
				if !slices.ContainsFunc(ds, func(d diag.Diagnostic) bool { return strings.Contains(d.Summary, w) }) {
					t.Errorf("no diagnostic says %q: %+v", w, ds)
				}
			}
		})
	}
}

// The path is the same for every deployment, so the policy is not given what
// differs between them.
func TestTheRolePathCannotDependOnTheDeployment(t *testing.T) {
	defs := defsOf(t, map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev")})
	_, ds := NameTable(defs, fakePolicy{name: constName("x"), path: func(p string, e naming.Environment) (string, error) {
		if e.Account != "" || e.Region != "" || e.Type != "dev" {
			t.Errorf("the policy was given %+v", e)
		}
		return "/" + p + "/" + e.Name + "/", nil
	}})
	if len(ds) != 0 {
		t.Errorf("diagnostics = %+v", ds)
	}
}

// The denial of reading parameters is built on this path, so it is checked as the
// roles' is.
func TestABadParameterPathIsRefused(t *testing.T) {
	defs := defsOf(t, map[string]string{
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"), "rdk/prod.yaml": envYAML("prod", "prod", "workloads-prod"),
	})
	path := func(f func(project, env string) string) func(string, naming.Environment) (string, error) {
		return func(p string, e naming.Environment) (string, error) {
			if e.Account != "" || e.Region != "" || e.Type == "" {
				t.Errorf("the policy was given %+v", e)
			}
			return f(p, e.Name), nil
		}
	}
	for name, c := range map[string]struct {
		path func(string, naming.Environment) (string, error)
		code string
		want string
	}{
		"malformed":                    {path(func(p, e string) string { return p + "/" + e }), diag.CodeInternal, "begin and end"},
		"every parameter":              {path(func(p, e string) string { return "/" }), diag.CodeInternal, "every parameter in the account"},
		"a wildcard":                   {path(func(p, e string) string { return "/" + p + "/" + e + "*/" }), diag.CodeInternal, "only letters"},
		"AWS's":                        {path(func(p, e string) string { return "/aws/" + p + "/" + e + "/" }), diag.CodeInternal, "AWS keeps"},
		"one for two environments":     {path(func(p, e string) string { return "/x/" + p + "/" }), diag.CodeInternal, "one holds the other"},
		"one environment's in another": {path(func(p, e string) string { return "/x/" + p + "/" + strings.TrimPrefix(e+"/", "dev/") }), diag.CodeInternal, "one holds the other"},
		"the same for every project":   {path(func(p, e string) string { return "/x/" + e + "/" }), diag.CodeInternal, "another project overlap"},
		"none":                         {func(string, naming.Environment) (string, error) { return "", errors.New("no way") }, diag.CodeNameNotPossible, "no way"},
	} {
		_, ds := NameTable(defs, fakePolicy{name: constName("x"), parameters: c.path})
		if len(ds) == 0 || !slices.ContainsFunc(ds, func(d diag.Diagnostic) bool { return strings.Contains(d.Summary, c.want) }) {
			t.Errorf("%s: no diagnostic says %q: %+v", name, c.want, ds)
		}
		for _, d := range ds {
			if d.Code != c.code || d.File != "config.yaml" || !strings.Contains(d.Summary, "SSM parameters") {
				t.Errorf("%s: %+v", name, d)
			}
		}
	}
	if _, ds := NameTable(defs, fakePolicy{name: constName("x"), parameters: path(func(p, e string) string { return "/" + e + "/" + p + "/" })}); len(ds) > 0 {
		t.Errorf("a good one is refused: %+v", ds)
	}
}
