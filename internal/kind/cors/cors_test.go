package cors

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func attrs(v any) map[string]any { return map[string]any{Field: v} }

func TestOriginsAsABrowserSendsThem(t *testing.T) {
	for _, origin := range []string{
		"https://app.example.com", "https://app.example.com:8443", "https://xn--bcher-kva.example", "https://10.0.0.1", "https://[2001:db8::1]:8443",
		"http://localhost", "http://localhost:5173", "http://127.0.0.1:5173", "http://[::1]:5173", "https://localhost:5173",
		"https://app.example.com:80", "http://localhost:443", // each is the other scheme's port, which a browser does send
	} {
		if fe := Validate(attrs([]string{origin})); fe != nil {
			t.Errorf("%s: %+v", origin, fe)
		}
	}
	for name, v := range map[string]any{"an empty list": []string{}, "no pages in prod": schema.ByType{"default": []string{"http://localhost:5173"}, "prod": []string{}}} {
		if fe := Validate(attrs(v)); fe != nil {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	if fe := Validate(map[string]any{}); fe != nil {
		t.Errorf("none: %+v", fe)
	}
}

// Each hint says what to write, and where that can be known it is the whole origin.
func TestOriginsThatNoBrowserSends(t *testing.T) {
	for origin, want := range map[string]struct{ why, hint string }{
		"https://app.example.com/":          {"has a slash at the end", "write https://app.example.com"},
		"https://app.example.com/inbox":     {"has a path", "write https://app.example.com"},
		"https://app.example.com?a=b":       {"has a query", "write https://app.example.com"},
		"https://app.example.com?":          {"has a query", "write https://app.example.com"},
		"https://app.example.com#top":       {"has a part after #", "write https://app.example.com"},
		"https://app.example.com#":          {"has a part after #", "write https://app.example.com"},
		"https://me@app.example.com":        {"has a user name", "write https://app.example.com"},
		"https://App.example.com":           {"has capitals", "write https://app.example.com"},
		"HTTPS://app.example.com":           {"has capitals", "write https://app.example.com"},
		"https://app.example.com:443":       {"leaves out", "write https://app.example.com"},
		"http://localhost:80":               {"leaves out", "write http://localhost"},
		"https://[::1]:443":                 {"leaves out", "write https://[::1]"},
		"https://app.example.com:08443":     {"has a port that starts with 0", "write https://app.example.com:8443"},
		"*":                                 {"has a *", "list each"},
		"https://*.example.com":             {"has a *", "list each"},
		"null":                              {"no address of its own", "http://localhost:5173"},
		"":                                  {"does not start with https://", "https://app.example.com"},
		"app.example.com":                   {"does not start with https://", "https://app.example.com"},
		"//app.example.com":                 {"does not start with https://", "https://app.example.com"},
		"ftp://app.example.com":             {"does not start with https://", "https://app.example.com"},
		"https:app.example.com":             {"does not start with https://", "https://app.example.com"},
		"https://":                          {"has no host", "https://app.example.com"},
		"https://:8443":                     {"has no host", "https://app.example.com"},
		" https://app.example.com":          {"has a space", "https://app.example.com"},
		"https://app.example.com\u200b":     {"has a space", "https://app.example.com"},
		`https:\\app.example.com`:           {`has a \`, "https://app.example.com"},
		"https://app.example.com:":          {"has a port", "https://app.example.com"},
		"https://app.example.com:0":         {"has a port", "https://app.example.com"},
		"https://app.example.com:65536":     {"has a port", "https://app.example.com"},
		"https://app.example.com:web":       {"is not an address", "https://app.example.com"},
		"https://bücher.example":            {"has a host", "xn--"},
		"https://a..example.com":            {"has a host", "lowercase"},
		"https://127.1":                     {"has a host", "lowercase"},
		"https://10.0.0.01":                 {"has a host", "lowercase"},
		"https://0x7f000001":                {"has a host", "lowercase"},
		"https://[0:0::1]":                  {"has a host", "lowercase"},
		"http://app.example.com":            {"is http", "use https"},
		"http://app.localhost:5173":         {"is http", "use https"},
		"http://localhost.example.com:5173": {"is http", "use https"},
	} {
		fe := Validate(attrs([]string{"https://ok.example.com", origin}))
		if fe == nil {
			t.Errorf("%q is taken", origin)
			continue
		}
		if fe.Code != diag.CodeCORSOrigin || fe.Field != "cors_origins[1]" || !strings.Contains(fe.Summary, want.why) || !strings.Contains(fe.Hint, want.hint) {
			t.Errorf("%q: %+v", origin, fe)
		}
		// A hint that ends in an origin gives the whole of it.
		if strings.HasPrefix(want.hint, "write ") && fe.Hint != want.hint {
			t.Errorf("%q: the hint is %q", origin, fe.Hint)
		}
	}
}

func TestAWrongOriginByType(t *testing.T) {
	good, bad := []string{"https://ok.example.com"}, []string{"https://ok.example.com", "https://ok.example.com/"}
	for field, v := range map[string]schema.ByType{
		"cors_origins.prod[1]":    {"default": good, "prod": bad},
		"cors_origins.default[1]": {"default": bad, "prod": bad}, // the first by name
	} {
		if fe := Validate(attrs(v)); fe == nil || fe.Field != field {
			t.Errorf("%s: %+v", field, fe)
		}
	}
}

// A list for prod is only for prod, so it is refused whether or not there is a prod yet.
func TestAListForProdHasNoOwnComputer(t *testing.T) {
	for _, origin := range []string{"http://localhost:5173", "https://localhost:5173", "http://127.0.0.1", "https://[::1]", "https://127.0.0.2", "https://app.localhost"} {
		fe := Validate(attrs(schema.ByType{"dev": []string{origin}, "prod": []string{origin}}))
		if fe == nil || fe.Code != diag.CodeCORSOrigin || fe.Field != "cors_origins.prod[0]" || !strings.Contains(fe.Summary, "own computer") {
			t.Errorf("%s: %+v", origin, fe)
		}
	}
}

func TestAnOwnComputerThatReachesProd(t *testing.T) {
	const own = "http://localhost:5173"
	list := []string{"https://app.example.com", own}
	dev, live, backup := schema.Settings{Where: "in test", Type: "dev"}, schema.Settings{Where: "in live", Type: "prod"}, schema.Settings{Where: "in backup", Type: "prod"}
	for name, tt := range map[string]struct {
		value any
		in    []schema.Settings
		field string
		where string
	}{
		"one list":               {list, []schema.Settings{dev, live}, "cors_origins[1]", "in live"},
		"one list, two prods":    {list, []schema.Settings{backup, live}, "cors_origins[1]", "in backup and in live"},
		"the default":            {schema.ByType{"default": list}, []schema.Settings{dev, live}, "cors_origins.default[1]", "in live"},
		"no prod":                {list, []schema.Settings{dev}, "", ""},
		"no environments":        {list, []schema.Settings{{Where: "in an environment of type prod"}}, "", ""},
		"prod has its own":       {schema.ByType{"default": list, "prod": []string{}}, []schema.Settings{dev, live}, "", ""},
		"nothing of the own one": {list[:1], []schema.Settings{dev, live}, "", ""},
		"no field":               {nil, []schema.Settings{live}, "", ""},
	} {
		fes := CheckProd(attrs(tt.value), tt.in)
		if tt.field == "" {
			if len(fes) > 0 {
				t.Errorf("%s: %+v", name, fes)
			}
			continue
		}
		if len(fes) != 1 || fes[0].Code != diag.CodeCORSOrigin || fes[0].Field != tt.field || !strings.Contains(fes[0].Summary, own) || !strings.Contains(fes[0].Summary, tt.where+",") || !strings.Contains(fes[0].Hint, "prod:") {
			t.Errorf("%s: %+v", name, fes)
		}
	}
}

func TestInput(t *testing.T) {
	for name, v := range map[string]any{"a list": []string{"https://a.example.com"}, "none": []string{}, "a reference": "${var.x}"} {
		if err := Chosen("s3-bucket", v); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := Chosen("s3-bucket", schema.ByType{"default": []string{}}); err == nil {
		t.Error("a list by type of environment is given to the module")
	}
}
