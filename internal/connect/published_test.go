package connect

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// fakeLogin has a value for each app that its definition lists, and the names of its values are
// not those of its outputs.
type fakeLogin struct{ broken map[string]string }

func (fakeLogin) Name() string                                      { return "login" }
func (fakeLogin) Schema() schema.Kind                               { return schema.Kind{Name: "login"} }
func (fakeLogin) ModuleCall(map[string]any) (map[string]any, error) { return nil, nil }
func (fakeLogin) apps(attrs map[string]any) []string                { a, _ := attrs["apps"].([]string); return a }
func (f fakeLogin) Outputs(attrs map[string]any) []string {
	out := []string{"issuer_url"}
	for _, a := range f.apps(attrs) {
		out = append(out, "client_id_of_"+a)
	}
	slices.Sort(out)
	return out
}
func (f fakeLogin) Publishable(attrs map[string]any) offer.Publishable {
	if f.broken != nil {
		return offer.Publishable{Values: f.broken}
	}
	apps := f.apps(attrs)
	if len(apps) == 0 {
		return offer.Publishable{}
	}
	values := map[string]string{"issuer": "issuer_url"}
	for _, a := range apps {
		values[a+"-client-id"] = "client_id_of_" + a
	}
	return offer.Publishable{Values: values}
}

func withLogin(l fakeLogin) func(string) (kind.Kind, bool) {
	return func(name string) (kind.Kind, bool) {
		if name == "login" {
			return l, true
		}
		return kind.Lookup(name)
	}
}

func publisher(name string, addresses map[string]any) parse.Definition {
	return parse.Definition{Kind: "published-addresses", Name: name, File: name + ".yaml", Attrs: map[string]any{"name": name, "addresses": addresses}}
}

func address(target string, values ...string) map[string]any {
	out := map[string]any{"target": target}
	if len(values) > 0 {
		m := map[string]any{}
		for _, v := range values {
			name, output, _ := strings.Cut(v, "=")
			m[name] = output
		}
		out["values"] = m
	}
	return out
}

func reader(name, project string, addresses map[string]any) parse.Definition {
	return parse.Definition{Kind: "external-addresses", Name: name, File: name + ".yaml", Attrs: map[string]any{"name": name, "project": project, "addresses": addresses}}
}

var (
	config = parse.Definition{Kind: "config", Name: "config", File: "config.yaml", Attrs: map[string]any{"name": "demo"}}
	mail   = parse.Definition{Kind: "terraform", Name: "mail", File: "mail.yaml", Attrs: map[string]any{"name": "mail", "outputs": map[string]any{
		"endpoint_url": map[string]any{"description": "d"}, "function_arn": map[string]any{"description": "d"}}}}
	bucket = parse.Definition{Kind: "s3-bucket", Name: "photos", File: "photos.yaml", Attrs: map[string]any{"name": "photos"}}
	login  = parse.Definition{Kind: "login", Name: "users", File: "users.yaml", Attrs: map[string]any{"name": "users", "apps": []string{"web", "phone"}}}
)

func TestPublishedAddressesAreResolved(t *testing.T) {
	defs := []parse.Definition{config, mail, login,
		publisher("entry", map[string]any{"mail": address("mail", "url=endpoint_url", "arn=function_arn"), "login": address("users")})}
	g, ds := ResolveWith(defs, withLogin(fakeLogin{}), Names{})
	if len(ds) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	n, _ := g.Node("entry")
	want := []PublishedValue{
		{"login", "issuer", "users", "login", "${module.users.issuer_url}"},
		{"login", "phone-client-id", "users", "login", "${module.users.client_id_of_phone}"},
		{"login", "web-client-id", "users", "login", "${module.users.client_id_of_web}"},
		{"mail", "arn", "mail", "terraform", "${module.mail.function_arn}"},
		{"mail", "url", "mail", "terraform", "${module.mail.endpoint_url}"},
	}
	if !slices.Equal(n.Publishes, want) {
		t.Errorf("publishes %+v", n.Publishes)
	}
	m, _ := g.Node("mail")
	if !slices.Equal(m.PublishedAs, []PublishedAs{{"entry", "mail", "arn"}, {"entry", "mail", "url"}}) {
		t.Errorf("published as %+v", m.PublishedAs)
	}
}

func TestWhatCannotBePublishedIsRefused(t *testing.T) {
	bare := mail
	bare.Attrs = map[string]any{"name": "mail"}
	alone := login
	alone.Attrs = map[string]any{"name": "users"}
	for name, c := range map[string]struct {
		broken    map[string]string
		mail      parse.Definition
		login     parse.Definition
		addresses map[string]any
		more      []parse.Definition
		code      string
		field     string
		says      []string
	}{
		"unknown target": {addresses: map[string]any{"a": address("mial")}, code: diag.CodeReferenceResourceUnknown, field: "addresses.a.target", says: []string{`did you mean "mail"`}},
		"a bucket": {addresses: map[string]any{"a": address("photos")}, code: diag.CodeAddressTargetUnsupported, field: "addresses.a.target",
			says: []string{`"s3-bucket" is not an entry point for other projects`, "can be a target here: mail, users"}},
		"a login without apps":      {login: alone, addresses: map[string]any{"a": address("users")}, code: diag.CodeAddressTargetUnsupported, field: "addresses.a.target", says: []string{"can be a target here: mail"}},
		"itself":                    {addresses: map[string]any{"a": address("entry")}, code: diag.CodeAddressTargetUnsupported, field: "addresses.a.target", says: []string{"published-addresses"}},
		"a module, no values":       {addresses: map[string]any{"a": address("mail")}, code: diag.CodeAddressValues, field: "addresses.a", says: []string{"it has endpoint_url, function_arn"}},
		"a module, no outputs":      {mail: bare, addresses: map[string]any{"a": address("mail")}, code: diag.CodeAddressValues, field: "addresses.a", says: []string{"add one under outputs in mail.yaml"}},
		"an undeclared output":      {addresses: map[string]any{"a": address("mail", "url=endpoint")}, code: diag.CodeReferenceOutputUnknown, field: "addresses.a.values.url", says: []string{`"endpoint" of "mail"`, "endpoint_url, function_arn"}},
		"values it cannot have":     {addresses: map[string]any{"a": address("users", "url=issuer_url")}, code: diag.CodeAddressValues, field: "addresses.a.values", says: []string{"always publishes issuer, phone-client-id, web-client-id", "remove values"}},
		"a kind without the output": {broken: map[string]string{"issuer": "nope"}, addresses: map[string]any{"a": address("users")}, code: diag.CodeInternal, field: "addresses.a", says: []string{`"nope"`}},
		"a kind with a bad name":    {broken: map[string]string{"Issuer": "issuer_url"}, addresses: map[string]any{"a": address("users")}, code: diag.CodeInternal, field: "addresses.a", says: []string{`"Issuer"`}},
		"one address twice": {addresses: map[string]any{"a": address("users")}, more: []parse.Definition{publisher("other", map[string]any{"a": address("mail", "url=endpoint_url")})},
			code: diag.CodeAddressDuplicate, field: "addresses.a", says: []string{"published in entry.yaml already"}},
		"one variable twice": {addresses: map[string]any{"a-b": address("mail", "c=endpoint_url")}, more: []parse.Definition{publisher("other", map[string]any{"a": address("mail", "b-c=endpoint_url")})},
			code: diag.CodeAddressVariableClash, field: "addresses.a", says: []string{"ending in A_B_C"}},
	} {
		m, l := mail, login
		if c.mail.Name != "" {
			m = c.mail
		}
		if c.login.Name != "" {
			l = c.login
		}
		defs := append([]parse.Definition{config, m, l, bucket, publisher("entry", c.addresses)}, c.more...)
		_, ds := ResolveWith(defs, withLogin(fakeLogin{c.broken}), Names{})
		if len(ds) != 1 || ds[0].Code != c.code || ds[0].Field != c.field {
			t.Errorf("%s: diagnostics = %+v", name, ds)
			continue
		}
		for _, s := range c.says {
			if !strings.Contains(ds[0].Summary+ds[0].Hint, s) {
				t.Errorf("%s: %+v does not say %q", name, ds[0], s)
			}
		}
	}
}

func TestExternalAddressesReachAFunctionAndAModule(t *testing.T) {
	wanted := map[string]any{"api": []string{"url", "arn"}, "login": []string{"web-client-id"}}
	fn := parse.Definition{Kind: "lambda", Name: "reader", File: "reader.yaml", Attrs: map[string]any{"name": "reader"}, Connections: []parse.Connection{{Target: "core"}}}
	module := mail
	module.Connections = []parse.Connection{{Target: "core"}}
	g, ds := ResolveWith([]parse.Definition{config, fn, module, reader("core", "jmail-core", wanted)}, kind.Lookup, Names{Environments: []string{"dev"}})
	if errs, _ := Split(ds); len(errs) != 0 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	for name, want := range map[string]map[string]string{
		"reader": {"CORE_API_ARN": "api/arn", "CORE_API_URL": "api/url", "CORE_LOGIN_WEB_CLIENT_ID": "login/web-client-id"},
		"mail":   {"var.core.api_arn": "api/arn", "var.core.api_url": "api/url", "var.core.login_web_client_id": "login/web-client-id"},
	} {
		n, _ := g.Node(name)
		if len(n.Out) != 1 || len(n.Out[0].Grants) != 0 || len(n.Out[0].Rendered) != len(want) {
			t.Errorf("%s: %+v", name, n.Out)
			continue
		}
		for _, r := range n.Out[0].Rendered {
			p, ok := r.Pair()
			if !ok || p.Value != `${module.core.values["`+want[p.Key]+`"]}` {
				t.Errorf("%s: %+v", name, p)
			}
		}
	}
}

// An address's length is not known, so a few are nothing to report, and many are a warning. That
// the target has no physical name does not hide it, as a name that could not be made would.
func TestManyExternalAddressesAreAWarning(t *testing.T) {
	fn := parse.Definition{Kind: "lambda", Name: "reader", File: "reader.yaml", Attrs: map[string]any{"name": "reader"}, Connections: []parse.Connection{{Target: "core"}}}
	for n, want := range map[int][]string{5: nil, 100: {diag.CodeEnvironmentSizeUnchecked}} {
		var values []string
		for i := range n {
			values = append(values, fmt.Sprintf("value-%d", i))
		}
		_, ds := ResolveWith([]parse.Definition{config, fn, reader("core", "jmail-core", map[string]any{"api": values})}, kind.Lookup, Names{Environments: []string{"dev"}})
		var got []string
		for _, d := range ds {
			got = append(got, d.Code)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%d addresses: diagnostics = %+v", n, ds)
		}
	}
}

func TestReadersThatAreRefused(t *testing.T) {
	api := map[string]any{"api": []string{"url"}}
	module := mail
	module.Connections = []parse.Connection{{Target: "core"}}
	for name, c := range map[string]struct {
		defs              []parse.Definition
		code, file, field string
	}{
		"its own project":           {[]parse.Definition{reader("core", "demo", api)}, diag.CodeExternalOwnProject, "core.yaml", "project"},
		"one project in two":        {[]parse.Definition{reader("core", "x", api), reader("more", "x", map[string]any{"b": []string{"url"}})}, diag.CodeExternalProjectDuplicate, "more.yaml", "project"},
		"no attribute of a module":  {[]parse.Definition{module, reader("core", "x", map[string]any{"2fa": []string{"url"}})}, diag.CodeConnectionBadKey, "mail.yaml", "connections.core"},
		"the name of rdk's policy":  {[]parse.Definition{module, reader("core", "x", map[string]any{"policy": []string{"json"}})}, diag.CodeConnectionBadKey, "mail.yaml", "connections.core"},
		"the name of rdk's others'": {[]parse.Definition{module, reader("core", "x", map[string]any{"policy": []string{"statements"}})}, diag.CodeConnectionBadKey, "mail.yaml", "connections.core"},
	} {
		_, ds := ResolveWith(append([]parse.Definition{config}, c.defs...), kind.Lookup, Names{})
		if len(ds) != 1 || ds[0].Code != c.code || ds[0].File != c.file || ds[0].Field != c.field {
			t.Errorf("%s: diagnostics = %+v", name, ds)
		}
	}
}
