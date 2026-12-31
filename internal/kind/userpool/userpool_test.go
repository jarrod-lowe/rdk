package userpool

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func client(back, out any) map[string]any {
	return map[string]any{"description": "An app", "return_to": back, "log_out_to": out}
}

func pool(scopes, clients map[string]any) map[string]any {
	return map[string]any{"name": "people", "description": "d", "scopes": scopes, "clients": clients}
}

var (
	api  = map[string]any{"api": "Read your notes"}
	good = []string{"https://app.example.com/callback"}
)

func TestAddresses(t *testing.T) {
	for _, ok := range []string{
		"https://app.example.com", "https://app.example.com/", "https://app.example.com/a/b?c=d&e=%20f", "https://app.example.com:8443/x", "https://a.b-c.example/~me",
		"http://localhost", "http://localhost:8765/callback", "http://127.0.0.1:1/", "http://[::1]:65535/done", "https://localhost/", "https://app.example.com/a@b",
	} {
		if why, _ := wrongAddress(ok); why != "" {
			t.Errorf("%s: %s", ok, why)
		}
	}
	for address, says := range map[string]string{
		"":                               "https://",
		"app.example.com":                "https://",
		"//app.example.com/":             "https://",
		"myapp://callback":               "https://",
		"HTTPS://app.example.com/":       "https://",
		"https:app.example.com":          "https://",
		"https://":                       "no host",
		"https:///callback":              "no host",
		"https://:443/":                  "no host",
		"http://app.example.com/":        "http",
		"http://localhost.example.com/":  "http",
		"http://127.0.0.2/":              "http",
		"http://[::2]/":                  "http",
		"https://app.example.com/#here":  "#",
		"https://app.example.com/#":      "#",
		"https://*.example.com/":         "*",
		"https://app.example.com/*":      "*",
		"https://me@app.example.com/":    "user name",
		"https://me:pw@app.example.com/": "user name",
		"http://localhost@evil.example/": "user name",
		"https://@app.example.com/":      "user name",
		"https://app.example.com/a b":    "space",
		" https://app.example.com/":      "space",
		"https://app.example.com/\n":     "space",
		"https://app.example.com/\u200b": "cannot be seen",
		"https://app.example.com\\@x/":   `\`,
		"https://App.example.com/":       "host",
		"https://bücher.example/":        "host",
		"https://a..example/":            "host",
		"https://app.example.com./":      "host",
		"https://[0:0::1]/":              "host",
		"https://app.example.com:/":      "port",
		"https://app.example.com:0/":     "port",
		"https://app.example.com:65536/": "port",
		"https://app.example.com:x/":     "browser can open",
		"https://app.example.com/%zz":    "browser can open",
	} {
		if why, hint := wrongAddress(address); !strings.Contains(why, says) || hint == "" {
			t.Errorf("%q: %q (%q), want %q", address, why, hint, says)
		}
	}
}

func many(n int, v any) map[string]any {
	out := map[string]any{}
	for i := range n {
		out[fmt.Sprintf("n%d", i)] = v
	}
	return out
}

func TestValidate(t *testing.T) {
	asks := func(scopes ...string) map[string]any {
		c := client(good, good)
		c["scopes"] = scopes
		return map[string]any{"web": c}
	}
	web := map[string]any{"web": client(good, good)}
	for name, attrs := range map[string]map[string]any{
		"plain":       pool(api, web),
		"by type":     pool(api, map[string]any{"web": client(schema.ByType{"default": good, "prod": good}, good)}),
		"the most":    pool(many(100, "d"), asks("n1")),
		"20 clients":  pool(api, many(20, client(good, good))),
		"49 scopes":   pool(many(49, "d"), web),
		"long names":  pool(map[string]any{strings.Repeat("s", 196): "d"}, map[string]any{strings.Repeat("c", 128): client(good, good)}),
		"some scopes": pool(map[string]any{"api": "d", "admin": "d"}, asks("admin")),
	} {
		if fe := validate(attrs); fe != nil {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	tests := func(logins any) map[string]any {
		p := pool(api, web)
		p["test_logins"] = logins
		return p
	}
	login := map[string]any{"description": "Tests"}
	asking := func(scopes ...string) map[string]any {
		return map[string]any{"tester": map[string]any{"description": "Tests", "scopes": scopes}}
	}
	for name, attrs := range map[string]map[string]any{
		"all scopes":                  tests(map[string]any{"tester": login}),
		"one scope":                   tests(asking("api")),
		"several logins":              tests(many(20, login)),
		"the longest one":             tests(map[string]any{strings.Repeat("t", 113): login}),
		"for as many projects as fit": tests(map[string]any{"a": forProjects(12), "b": forProjects(12)}),
	} {
		if fe := validate(attrs); fe != nil {
			t.Errorf("a test login: %s: %+v", name, fe)
		}
	}
	own := tests(asking("api"))
	own["allow_test_logins"] = true
	bad := []string{good[0], "http://app.example.com/"}
	for name, tt := range map[string]struct {
		attrs       map[string]any
		code, field string
	}{
		"no scopes":           {pool(map[string]any{}, web), diag.CodeEmptyField, "scopes"},
		"no clients":          {pool(api, map[string]any{}), diag.CodeEmptyField, "clients"},
		"101 scopes":          {pool(many(101, "d"), web), diag.CodeListTooLong, "scopes"},
		"21 clients":          {pool(api, many(21, client(good, good))), diag.CodeListTooLong, "clients"},
		"50 scopes for one":   {pool(many(50, "d"), web), diag.CodeListTooLong, "clients.web"},
		"a long scope":        {pool(map[string]any{strings.Repeat("s", 197): "d"}, web), diag.CodeStringTooLong, "scopes." + strings.Repeat("s", 197)},
		"a long client":       {pool(api, map[string]any{strings.Repeat("c", 129): client(good, good)}), diag.CodeStringTooLong, "clients." + strings.Repeat("c", 129)},
		"no such scope":       {pool(api, asks("api", "apy")), diag.CodePoolScopeUnknown, "clients.web.scopes[1]"},
		"a bad address":       {pool(api, map[string]any{"web": client(bad, good)}), diag.CodePoolAddress, "clients.web.return_to[1]"},
		"one after logout":    {pool(api, map[string]any{"web": client(good, bad)}), diag.CodePoolAddress, "clients.web.log_out_to[1]"},
		"one for a type":      {pool(api, map[string]any{"web": client(schema.ByType{"default": good, "prod": bad}, good)}), diag.CodePoolAddress, "clients.web.return_to.prod[1]"},
		"no test login":       {tests(map[string]any{}), diag.CodeEmptyField, "test_logins"},
		"21 test logins":      {tests(many(21, login)), diag.CodeListTooLong, "test_logins"},
		"a long test login":   {tests(map[string]any{strings.Repeat("t", 114): login}), diag.CodeStringTooLong, "test_logins." + strings.Repeat("t", 114)},
		"a test's scope":      {tests(asking("api", "apy")), diag.CodePoolScopeUnknown, "test_logins.tester.scopes[1]"},
		"too many projects":   {tests(map[string]any{"a": forProjects(13)}), diag.CodeListTooLong, "test_logins"},
		"allowed by itself":   {own, diag.CodePoolTestLoginsPolicy, "allow_test_logins"},
		"one for the default": {pool(api, map[string]any{"web": client(good, schema.ByType{"default": bad})}), diag.CodePoolAddress, "clients.web.log_out_to.default[1]"},
	} {
		if fe := validate(tt.attrs); fe == nil || fe.Code != tt.code || fe.Field != tt.field || fe.Summary == "" || fe.Hint == "" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

func TestModuleCall(t *testing.T) {
	const reference = `${var.settings["people"]["clients.web.return_to"]}`
	cli := client(good, good)
	cli["scopes"] = []string{"read", "api"}
	in := pool(map[string]any{"read": "r", "api": "a"}, map[string]any{"web": client(reference, good), "cli": cli})
	in["login_days"], in["deletion_protection"] = 7, false
	got, err := New().ModuleCall(in)
	want := map[string]any{"description": "d", "scopes": map[string]any{"read": "r", "api": "a"}, "login_days": 7, "deletion_protection": false,
		"clients": map[string]any{
			"web": map[string]any{"return_to": reference, "log_out_to": good, "scopes": []string{"api", "read"}},
			"cli": map[string]any{"return_to": good, "log_out_to": good, "scopes": []string{"api", "read"}},
		}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	in["test_logins"] = map[string]any{"all": map[string]any{"description": "d"}, "one": map[string]any{"description": "d", "scopes": []string{"api"}}}
	if got, _ := New().ModuleCall(in); !reflect.DeepEqual(got["test_logins"], map[string]any{"all": map[string]any{"scopes": []string{"api", "read"}}, "one": map[string]any{"scopes": []string{"api"}}}) {
		t.Errorf("test logins: %v", got["test_logins"])
	}
	if got["scopes"].(map[string]any)["api"] = "changed"; in["scopes"].(map[string]any)["api"] != "a" || cli["scopes"].([]string)[0] != "read" {
		t.Error("it changed the caller's map")
	}
	if got, _ := New().ModuleCall(pool(api, nil)); got["login_days"] != nil || got["deletion_protection"] != nil {
		t.Errorf("rdk's own values are not left to the module: %v", got)
	}
	if _, err := New().ModuleCall(pool(api, map[string]any{"web": client(schema.ByType{"default": good}, good)})); err == nil {
		t.Error("addresses that nobody chose went to the module")
	}
}

// rdk's own values are in the module and in the schema, which rdk explain and the README go
// by. They must be the same.
func TestTheModuleHasRdksOwnValues(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"login_days", "deletion_protection"} {
		f, _ := New().Schema().Field(name)
		_, block, _ := strings.Cut(string(b), `variable "`+name+`" {`)
		if block, _, _ = strings.Cut(block, "\n}"); f.RdkDefault == nil || !regexp.MustCompile(`default +=\s`+fmt.Sprint(f.RdkDefault)+"\n").MatchString(block) {
			t.Errorf("%s is not %v in the module", name, f.RdkDefault)
		}
	}
}

// The module cannot know the type of the environment, so it is off unless it is told, and rdk
// tells it: on, but for production.
func TestTestLoginsAreOffInProductionByDefault(t *testing.T) {
	f, _ := New().Schema().Field("allow_test_logins")
	if f.RdkDefault != true || !reflect.DeepEqual(f.RdkDefaultIn, map[string]any{"prod": false}) || f.Needs != "test_logins" {
		t.Errorf("%+v", f)
	}
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	if _, block, _ := strings.Cut(string(b), `variable "allow_test_logins" {`); !regexp.MustCompile(`^[^}]*default +=\sfalse\n`).MatchString(block) {
		t.Error("the module has test logins when nobody says")
	}
}

var (
	theTests  = []offer.Capability{offer.Principal, offer.KeyValue, offer.TestLogin}
	aFunction = []offer.Capability{offer.Principal, offer.KeyValue}
)

func TestAConnectionToATestLogin(t *testing.T) {
	attrs := pool(map[string]any{"read": "r", "api": "a"}, map[string]any{"web": client(good, good)})
	settings := map[string]any{"test_login": "load-tester"}
	if fe := New().CheckConnection("people", attrs, settings, theTests); fe == nil || fe.Code != diag.CodeConnectionTestLoginUnknown || !strings.Contains(fe.Hint, "add it to people") {
		t.Errorf("%+v", fe)
	}
	if New().HasTestLogins(attrs) || TestLoginScopes(attrs, settings) != nil {
		t.Error("a pool without test logins has one")
	}
	attrs["test_logins"] = map[string]any{"load-tester": map[string]any{"scopes": []string{"api"}}, "tester": map[string]any{}}
	if fe := New().CheckConnection("people", attrs, settings, theTests); fe != nil || !New().HasTestLogins(attrs) {
		t.Errorf("%+v", fe)
	}
	if fe := New().CheckConnection("people", attrs, map[string]any{"test_login": "web"}, theTests); fe == nil || !strings.Contains(fe.Hint, "load-tester, tester") {
		t.Errorf("a client that people use is a test login: %+v", fe)
	}
	if got := TestLoginScopes(attrs, settings); !reflect.DeepEqual(got, []string{"api"}) {
		t.Errorf("%v", got)
	}
	if got := TestLoginScopes(attrs, map[string]any{"test_login": "tester"}); !reflect.DeepEqual(got, []string{"api", "read"}) {
		t.Errorf("%v", got)
	}
	effects, err := New().Effects("people", attrs, settings, nil, theTests)
	if err != nil || len(effects) != 2 {
		t.Fatalf("%v, %v", effects, err)
	}
	policy, _ := effects[0].Policy()
	if output, suffix, _ := policy.Resources[0].Ref(); policy.Effect != "Allow" || len(policy.Resources) != 1 || output != "test_logins_arn" || suffix != "" || !reflect.DeepEqual(policy.Actions, SecretActions) {
		t.Errorf("%+v", policy)
	}
	pair, _ := effects[1].Pair()
	if output, _, _ := pair.Value.Ref(); pair.Key != "test_login_load_tester" || output != `test_logins["load-tester"]` {
		t.Errorf("%+v", pair)
	}
}

// A function gets what an app needs to log people in, and no leave to do anything.
func TestAConnectionToApps(t *testing.T) {
	limited := client(good, good)
	limited[scopesField] = []string{"read", "api"}
	attrs := pool(map[string]any{"read": "r", "api": "a", "admin": "b"}, map[string]any{"web": limited, "phone-app": client(good, good)})
	attrs["test_logins"] = map[string]any{"tester": map[string]any{}}
	settings := map[string]any{"apps": []string{"web", "phone-app"}}
	if fe := New().CheckConnection("people", attrs, settings, aFunction); fe != nil {
		t.Errorf("%+v", fe)
	}
	effects, err := New().Effects("people", attrs, settings, []string{"demo-dev-people", "demo-stage-people"}, aFunction)
	if err != nil {
		t.Fatal(err)
	}
	outputs, err := fs.ReadFile(New().ModuleFS(), "outputs.tf")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	lengths := map[string]offer.Length{}
	for _, e := range effects {
		p, ok := e.Pair()
		if !ok {
			t.Errorf("it gives more than values: %+v", e)
			continue
		}
		output, suffix, _ := p.Value.Ref()
		if name, _, _ := strings.Cut(output, "["); suffix != "" || !strings.Contains(string(outputs), `output "`+name+`" {`) {
			t.Errorf("the module has no output %q", output)
		}
		r, err := e.Render(func(output, suffix string) string { return output + suffix })
		if err != nil {
			t.Fatal(err)
		}
		rendered, _ := r.WithProject("demo").Pair()
		got[p.Key], lengths[p.Key] = output, rendered.ValueLength
	}
	want := map[string]string{"issuer": "issuer", "login_url": "login_url",
		"web_client_id": `client_ids["web"]`, "web_scopes": `client_scopes["web"]`,
		"phone_app_client_id": `client_ids["phone-app"]`, "phone_app_scopes": `client_scopes["phone-app"]`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	// Each value has to fit in the length that counts towards a function's limit.
	for key, value := range map[string]string{
		"issuer":           "https://issuer-cognito-idp.ap-southeast-2.amazonaws.com/ap-southeast-2_AbCdEfGhI",
		"login_url":        "https://demo-stage-people.auth.ap-southeast-2.amazoncognito.com",
		"web_client_id":    "1example23456789abcdefghij",
		"web_scopes":       "openid demo/api demo/read",
		"phone_app_scopes": "openid demo/admin demo/api demo/read",
	} {
		least, known := lengths[key].Min()
		most, bounded := lengths[key].Max()
		if !known || !bounded || len(value) < least || len(value) > most || strings.HasSuffix(key, "_scopes") && (least != len(value) || most != len(value)) {
			t.Errorf("%s: %q has %d bytes, and its length is said to be %d to %d", key, value, len(value), least, most)
		}
	}
	// The pool can have a domain name of its own, which is shorter or longer than Cognito's.
	for _, own := range []string{"https://a.b.c", "https://" + strings.Repeat("a", 63)} {
		least, _ := lengths["login_url"].Min()
		if most, _ := lengths["login_url"].Max(); len(own) < least || len(own) > most {
			t.Errorf("%s has %d bytes, and the length is said to be %d to %d", own, len(own), least, most)
		}
	}
	// Without the pool's name in some environment, only what is there without it is known.
	effects, _ = New().Effects("people", attrs, settings, []string{"demo-dev-people", ""}, aFunction)
	for _, e := range effects {
		if p, _ := e.Pair(); p.Key == "login_url" {
			if _, bounded := p.ValueLength.Max(); bounded {
				t.Errorf("%+v", p)
			}
		}
	}
}

func TestWhoMayConnectToWhatInAPool(t *testing.T) {
	attrs := pool(api, map[string]any{"web": client(good, good), "cli": client(good, good)})
	attrs["test_logins"] = map[string]any{"tester": map[string]any{}}
	apps, login := map[string]any{"apps": []string{"web"}}, map[string]any{"test_login": "tester"}
	both := map[string]any{"apps": []string{"web"}, "test_login": "tester"}
	for name, tt := range map[string]struct {
		settings          map[string]any
		consumer          []offer.Capability
		code, field, hint string
	}{
		"a function, an app":        {apps, aFunction, "", "", ""},
		"tests, a login":            {login, theTests, "", "", ""},
		"a function, a login":       {login, aFunction, diag.CodeConnectionCapabilityMissing, "test_login", "apps: [cli, web]"},
		"a function, both":          {both, aFunction, diag.CodeConnectionCapabilityMissing, "test_login", "apps: [cli, web]"},
		"a function, neither":       {map[string]any{}, aFunction, diag.CodeMissingField, "apps", "cli, web"},
		"tests, an app":             {apps, theTests, diag.CodeConnectionAppsRefused, "apps", "test_login"},
		"tests, both":               {both, theTests, diag.CodeConnectionAppsRefused, "apps", "test_login"},
		"tests, neither":            {map[string]any{}, theTests, diag.CodeMissingField, "test_login", "tester"},
		"no such app":               {map[string]any{"apps": []string{"web", "wbe"}}, aFunction, diag.CodeConnectionAppUnknown, "apps[1]", "cli, web"},
		"a test login is no app":    {map[string]any{"apps": []string{"tester"}}, aFunction, diag.CodeConnectionAppUnknown, "apps[0]", "cli, web"},
		"an app is no login, tests": {map[string]any{"test_login": "web"}, theTests, diag.CodeConnectionTestLoginUnknown, "test_login", "tester"},
	} {
		fe := New().CheckConnection("people", attrs, tt.settings, tt.consumer)
		if tt.code == "" {
			if fe != nil {
				t.Errorf("%s: %+v", name, fe)
			}
			continue
		}
		if fe == nil || fe.Code != tt.code || fe.Field != tt.field || !strings.Contains(fe.Hint, tt.hint) || fe.Summary == "" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

// forProjects is a test login for n other projects, whose names are as long as they can be.
func forProjects(n int) map[string]any {
	var names []string
	for i := range n {
		names = append(names, fmt.Sprintf("p%02d%s", i, strings.Repeat("x", 17)))
	}
	return map[string]any{"description": "Tests", "used_by_projects": names}
}

// Only a login that is for other projects too is published, with all that their tests need.
func TestATestLoginForOtherProjects(t *testing.T) {
	attrs := pool(api, map[string]any{"web": client(good, good)})
	attrs["test_logins"] = map[string]any{"tester": map[string]any{"description": "d"}, "web": map[string]any{"description": "d", "used_by_projects": []string{"jmail-web", "admin"}}}
	values := New().Publishable(attrs).Values
	if len(values) != 4 || values[3] != (offer.PublishableValue{Name: "web-test-login", Output: "project_test_logins", Key: "web"}) || !slices.Contains(New().Outputs(attrs), "project_test_logins") {
		t.Errorf("%+v", values)
	}
	if got := New().ForProjects(attrs); !reflect.DeepEqual(got, map[string][]string{"web": {"jmail-web", "admin"}}) {
		t.Errorf("%v", got)
	}
	call, err := New().ModuleCall(attrs)
	want := map[string]any{"tester": map[string]any{"scopes": []string{"api"}}, "web": map[string]any{"scopes": []string{"api"}, "used_by_projects": []string{"admin", "jmail-web"}}}
	if err != nil || !reflect.DeepEqual(call["test_logins"], want) {
		t.Errorf("%v, %v", call["test_logins"], err)
	}
	if got := fmt.Sprint(New().CatalogueItem(attrs)); !strings.Contains(got, "`web` is also for the projects admin, jmail-web") {
		t.Error(got)
	}
	if got := projectsTag(attrs); got != "/admin/jmail-web/" {
		t.Errorf("the tag is %q", got)
	}
}

// Nobody else can have any other test login: it is not among what others may refer to or publish, and
// what a person's app needs has no word of it.
func TestTestLoginsAreNotPublished(t *testing.T) {
	attrs := pool(api, map[string]any{"web": client(good, good)})
	attrs["test_logins"] = map[string]any{"tester": map[string]any{"description": "d"}}
	if out := fmt.Sprint(New().Outputs(attrs), New().Publishable(attrs), New().TokenScopes(attrs, "demo")); strings.Contains(out, "test") {
		t.Error(out)
	}
}

func TestNameNeeds(t *testing.T) {
	got, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	// Two accounts cannot have one login address in a Region.
	n := got[0]
	if n.Input != "name" || n.Namespace != "aws/cognito-domain/ap-southeast-2" || n.Shape.MaxLength != 63 || n.Shape.Global || n.Shape.Valid() != nil ||
		!reflect.DeepEqual(n.Shape.Words, []string{"aws", "amazon", "cognito"}) {
		t.Errorf("%+v", n)
	}
}

func TestCatalogueItem(t *testing.T) {
	got := New().CatalogueItem(pool(api, map[string]any{
		"web": client(schema.ByType{"default": good, "prod": []string{"https://a.example.com/", "https://b.example.com/"}}, schema.ByType{"default": good}),
		"cli": client(good, good)}))
	var lines []string
	for _, f := range got {
		lines = append(lines, f.Name+": "+f.Value)
	}
	want := []string{
		"Scope `api`: Read your notes",
		"Client `cli`: An app",
		"Client `cli` goes back to: " + good[0],
		"Client `cli` after logging out, goes to: " + good[0],
		"Client `web`: An app",
		"Client `web` goes back to, in environments of any other type: " + good[0],
		"Client `web` goes back to, in environments of the type prod: https://a.example.com/, https://b.example.com/",
		"Client `web` after logging out, goes to, in every environment: " + good[0],
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("%s", strings.Join(lines, "\n"))
	}
}

// What an API asks for has to be what a token has. So the full name of a scope, which the
// function's own check compares, is the one that the module's output gives the API.
func TestTheScopesOfATokenAreTheModules(t *testing.T) {
	scopes := map[string]any{"api": "a", "admin": "b", "spare": "c"}
	limited := client(good, good)
	limited[scopesField] = []string{"api"}
	got := New().TokenScopes(pool(scopes, map[string]any{"web": limited, "cli": client(good, good)}), "demo")
	want := []schema.TokenScope{{Name: "admin", InToken: "demo/admin", Clients: []string{"cli"}}, {Name: "api", InToken: "demo/api", Clients: []string{"cli", "web"}}, {Name: "spare", InToken: "demo/spare", Clients: []string{"cli"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	if got := New().TokenScopes(pool(scopes, map[string]any{"web": limited}), "demo"); got[0].Clients != nil || got[2].Clients != nil {
		t.Errorf("a scope that no client may ask for has %+v", got)
	}
}

func TestAPoolTakesOneDomainName(t *testing.T) {
	render := func(target string) offer.Rendered {
		r, err := offer.DomainEffect(offer.Domain{Name: offer.RefTo("names", ""), Proof: offer.RefTo("proved", ""), Sites: offer.RefTo("sites", "")}).Render(func(output, _ string) string { return target + "." + output })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	got, err := New().ConnectionInputs([]offer.Rendered{render("main")})
	if err != nil || !reflect.DeepEqual(got, map[string]any{"domain_name": "main.names", "domain_proved": "main.proved", "domain_after": "main.sites"}) {
		t.Errorf("%v, %v", got, err)
	}
	if got, err := New().ConnectionInputs(nil); err != nil || len(got) != 0 {
		t.Errorf("without a name: %v, %v", got, err)
	}
	pair, _ := offer.Pair("K", offer.Literal("v"), offer.Exactly(1)).Render(nil)
	for name, effects := range map[string][]offer.Rendered{"two names": {render("main"), render("other")}, "a pair": {pair}} {
		if _, err := New().ConnectionInputs(effects); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	main, other := emit.Connected{Target: "main"}, emit.Connected{Target: "other"}
	if fe := New().CheckLinks([]emit.Connected{main}); fe != nil {
		t.Errorf("one name: %+v", fe)
	}
	if fe := New().CheckLinks([]emit.Connected{main, other}); fe == nil || fe.Code != diag.CodeConnectionMultiple || fe.Field != "connections.other" || !strings.Contains(fe.Summary, `in "main" and in "other"`) {
		t.Errorf("two names: %+v", fe)
	}
}
