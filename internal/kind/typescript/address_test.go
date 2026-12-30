package typescript

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func withSettings(source, allowed any) map[string]any {
	attrs := map[string]any{"name": "web", "description": "d", "bucket": "files"}
	if source != nil {
		attrs["settings_source"] = source
	}
	if allowed != nil {
		attrs["settings_allowed_addresses"] = allowed
	}
	return attrs
}

const (
	source = "https://core.example.com/web.json"
	api    = "https://api.example.com"
)

func TestTheAddressesOfSettings(t *testing.T) {
	type byType = schema.ByType
	list := []string{api}
	for name, tt := range map[string]struct {
		source, allowed any
		code, field     string // no code if it is right
	}{
		"none":                      {nil, nil, "", ""},
		"one for all":               {source, []string{api, "wss://live.example.com:8443/v1/chat", "https://api.example.com/"}, "", ""},
		"by type":                   {byType{"default": source, "prod": source}, byType{"default": list, "prod": list}, "", ""},
		"one of the two by type":    {byType{"default": source, "prod": source}, list, "", ""},
		"nothing allowed":           {source, nil, diag.CodeMissingField, "settings_allowed_addresses"},
		"a source that is http":     {"http://core.example.com/a.json", list, diag.CodeAppAddress, "settings_source"},
		"a source that is wss":      {"wss://core.example.com/a.json", list, diag.CodeAppAddress, "settings_source"},
		"a source of a type":        {byType{"default": source, "prod": "ftp://a.example.com"}, list, diag.CodeAppAddress, "settings_source.prod"},
		"an allowed one that isn't": {source, []string{api, "http://a.example.com"}, diag.CodeAppAddress, "settings_allowed_addresses[1]"},
		"an allowed one of a type":  {source, byType{"default": list, "prod": []string{"https://*.example.com"}}, diag.CodeAppAddress, "settings_allowed_addresses.prod[0]"},
	} {
		fe := New().Schema().Validate(withSettings(tt.source, tt.allowed))
		if (fe == nil) != (tt.code == "") || fe != nil && (fe.Code != tt.code || fe.Field != tt.field || fe.Hint == "") {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	for address, says := range map[string]string{
		"https://user:secret@a.example.com": "user name", "https://a.example.com/?key=secret": "? or a #", "https://a.example.com/#secret": "? or a #",
		"https://*.example.com": "a *", "https://a.example.com/a/../b": "..", "https://a.example.com/a/.": "..", "https://A.example.com": "small letters", "HTTPS://a.example.com": "does not begin",
		"https://a.example.com/%2e%2e": "plain", "https://a.example.com:0": "plain", "https://a.example.com:": "plain", "https://a.example.com:123456": "plain",
		"https://": "plain", "https:///a": "plain", "https://a..b": "plain", "https://-a.b": "plain", "https://a.example.com//b": "plain", `https://a.example.com\b`: "plain",
		"https://a.example.com/a b": "plain", "https://a.example.com/\n": "plain", "https://ä.example.com": "plain", "https://[::1]": "plain", " https://a.example.com": "does not begin", "": "does not begin",
	} {
		got := wrongAddress(address, "https", "wss")
		if !strings.Contains(got, says) || strings.Contains(got, "secret") {
			t.Errorf("%q: %q, want %q", address, got, says)
		}
	}
}

// What the scripts get. An app without settings is as it was.
func TestWhatThePipelineKnowsOfSettings(t *testing.T) {
	for want, attrs := range map[string]map[string]any{
		`{"name":"web","bucket":"files","keep_old_files_days":30}`: withSettings(nil, nil),
		`{"name":"web","bucket":"files","keep_old_files_days":30,"settings":{"source":{"default":"` + source + `"},"allowed_addresses":{"default":["` + api + `"],"prod":["` + api + `/v1"]}}}`: withSettings(source, schema.ByType{"default": []string{api}, "prod": []string{api + "/v1"}}),
	} {
		app, _ := New().PublishedApp(attrs)
		if b, err := json.Marshal(app); err != nil || string(b) != want {
			t.Errorf("%v: %s, want %s", err, b, want)
		}
		b, err := json.Marshal(New().TypeScriptApp(attrs))
		if has := strings.Contains(want, "settings"); err != nil || strings.Contains(string(b), `"settings":true`) != has {
			t.Errorf("%v: %s", err, b)
		}
	}
}

// A new app with settings gets a sample, and a page that says where they are. Any settings will do for it.
func TestTheStarterOfAnAppWithSettings(t *testing.T) {
	const mark = `    <meta name="settings" content="{{settings_file}}" />` + "\n"
	for _, has := range []bool{false, true} {
		attrs := withSettings(nil, nil)
		if has {
			attrs = withSettings(source, []string{api})
		}
		got := generatedFrom(t, attrs).seeds["typescript/web"]
		page := string(got["index.html"])
		if strings.Contains(page, mark) != has || strings.Contains(page, "@") || strings.Contains(page, "{{") != has || !strings.Contains(page, "    <link rel=\"icon\" href=\"/icon.svg\" />\n") {
			t.Errorf("with settings: %v\n%s", has, page)
		}
		if sample, there := got["settings.sample.json"]; there != has || has && string(sample) != "{}\n" {
			t.Errorf("with settings: %v, the sample is %q", has, sample)
		}
	}
}
