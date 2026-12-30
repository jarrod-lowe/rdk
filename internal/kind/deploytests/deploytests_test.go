package deploytests

import (
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
)

func TestNames(t *testing.T) {
	for name, good := range map[string]bool{
		"smoke": true, "a": true, "after-deploy": true, strings.Repeat("a", 32): true,
		"": false, "Smoke": false, "1st": false, "smoke-": false, "a_b": false, strings.Repeat("a", 33): false,
		"func": false, "main": false, "ma-in": false, "deploytest": false, "deploy-test": false,
		"testing": false, "url": false, "internal": false, "vendor": false,
	} {
		e := validate(map[string]any{"name": name})
		if (e == nil) != good || e != nil && (e.Code != diag.CodeBadDeployTestsName || e.Field != "name") {
			t.Errorf("%q: %+v", name, e)
		}
	}
}

func rendered(t *testing.T, effects ...offer.Effect) []offer.Rendered {
	t.Helper()
	var out []offer.Rendered
	for _, e := range effects {
		r, err := e.Render(func(o, s string) string { return "${module.core." + o + "}" + s })
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestWhatTheModuleGetsFromConnections(t *testing.T) {
	key := New().DeliveredKey("aws-endpoint", httpapi.ValueURL)
	if key != "RDK_API_AWS_ENDPOINT_URL" {
		t.Errorf("the address of an API is in %s", key)
	}
	on := func(path string) []offer.Value { return []offer.Value{offer.RefTo("execution_arn", path)} }
	got, err := New().ConnectionInputs(rendered(t,
		offer.Policy("Allow", []string{"execute-api:Invoke"}, on("/$default/GET/threads/*")),
		offer.Policy("Deny", []string{"execute-api:Invoke"}, on("/$default/GET/threads/mine")),
		offer.Pair(key, offer.RefTo("url", ""), offer.AtMost(100))))
	want := map[string]any{
		"policy_statements": []map[string]any{
			{"effect": "Allow", "actions": []string{"execute-api:Invoke"}, "resources": []string{"${module.core.execution_arn}/$default/GET/threads/*"}},
			{"effect": "Deny", "actions": []string{"execute-api:Invoke"}, "resources": []string{"${module.core.execution_arn}/$default/GET/threads/mine"}},
		},
		"values": map[string]string{key: "${module.core.url}"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v\n got %#v\nwant %#v", err, got, want)
	}
}

func TestTwoLoginsOfOnePoolNeedOnePolicy(t *testing.T) {
	secrets := func() offer.Effect {
		return offer.Policy("Allow", userpool.SecretActions, []offer.Value{offer.RefTo("test_logins_arn", "")})
	}
	got, err := New().ConnectionInputs(rendered(t, secrets(), secrets()))
	if statements, _ := got["policy_statements"].([]map[string]any); err != nil || len(statements) != 1 {
		t.Errorf("%v, %v", got, err)
	}
}

func TestWhatTheConnectionsComeToTogether(t *testing.T) {
	calls := func(names ...string) emit.Connected { return api(t, "core", withLogins, names...) }
	other := testLogins("tester")[0]
	other.Target = "staff"
	for name, tt := range map[string]struct {
		links []emit.Connected
		code  string
		says  string
	}{
		"no login needed":          {[]emit.Connected{calls("getStartup")}, "", ""},
		"a login that nobody uses": {append(testLogins("tester"), calls("getStartup")), "", ""},
		"a login":                  {append(testLogins("tester"), calls("getStartup", "getMe")), "", ""},
		"one for each scope":       {append(testLogins("tester", "all-of-it"), calls("getMe", "getAll")), "", ""},
		"no login":                 {[]emit.Connected{calls("getMe")}, diag.CodeConnectionTestLoginMissing, `"getMe" of "core" takes a login token of "people" with the scope "api"`},
		"another scope":            {append(testLogins("tester"), calls("getMe", "getAll")), diag.CodeConnectionTestLoginMissing, `"getAll"`},
		"another pool":             {[]emit.Connected{other, calls("getMe")}, diag.CodeConnectionTestLoginMissing, `"getMe"`},
		"no API":                   {testLogins("tester"), diag.CodeConnectionNoCalls, "no call"},
	} {
		fe := New().CheckLinks(tt.links)
		if tt.code == "" && fe != nil || tt.code != "" && (fe == nil || fe.Code != tt.code || !strings.Contains(fe.Summary, tt.says) || fe.Hint == "") {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

func TestTheRepositoryIsTheDeployments(t *testing.T) {
	got, err := New().ModuleCall(map[string]any{"name": "smoke", "repository": "someone/else"})
	if want := map[string]any{"environment": "${var.environment.name}", "repository": "${var.deployment.repository}"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
}

func TestTheRolesName(t *testing.T) {
	needs, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Type: "dev", Account: "a", Region: "ap-southeast-2"})
	if err != nil || len(needs) != 1 || needs[0].Input != New().NameInputs()[0] || needs[0].Shape.MaxLength != 64 {
		t.Errorf("%+v, %v", needs, err)
	}
}

// A job for tests names a GitHub environment that no deploy role trusts, and the other way
// round. The name of an environment of rdk's is too short to be one of the tests'.
func TestTheTestsEnvironmentIsNoEnvironmentOfRdks(t *testing.T) {
	module, err := fs.ReadFile(New().ModuleFS(), "main.tf")
	if err != nil || !strings.Contains(string(module), ":environment:rdk-tests-${var.environment}\"") {
		t.Fatalf("the role trusts another GitHub environment: %v", err)
	}
	if len("rdk-tests-") < environment.MaxNameLen {
		t.Errorf("an environment's name has %d characters, so it can be rdk-tests- with something after it", environment.MaxNameLen)
	}
}
