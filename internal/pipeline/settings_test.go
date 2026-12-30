package pipeline

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/kind/typescript"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// What the app needs, and settings that have it.
const (
	sampleSettings = `{"api": "https://api.example.com/v1", "login": {"client_id": "abc-123", "scopes": ["openid", "email"]}, "limit": 5, "beta": false}`
	goodSettings   = `{"login": {"scopes": ["openid"], "client_id": "xyz_9"}, "api": "https://api.example.com/v1/", "limit": 9.5, "beta": true, "more": null}`
	goodCanonical  = `{"api":"https://api.example.com/v1/","beta":true,"limit":9.5,"login":{"client_id":"xyz_9","scopes":["openid"]},"more":null}` + "\n"
	markedPage     = "<meta name=\"settings\" content=\"{{settings_file}}\" />\n<meta http-equiv=\"Content-Security-Policy\" content=\"connect-src 'self' {{settings.api}}\" />\n<p>{{settings.login.scopes}} ü $& \\1</p>\n"
)

// source is where the settings of the app web are, over https with a certificate that only the
// test's curl accepts.
type source struct {
	*httptest.Server
	mu      sync.Mutex
	asked   []*http.Request
	answers []http.HandlerFunc // each once, and the last for ever
}

func (o *source) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.asked)
}

func says(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(goodSettings))
	}
}

func (s *sandbox) source(answers ...http.HandlerFunc) *source {
	s.t.Helper()
	o := &source{answers: answers}
	o.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.asked = append(o.asked, r)
		answer := o.answers[min(len(o.asked), len(o.answers))-1]
		o.mu.Unlock()
		answer(w, r)
	}))
	s.t.Cleanup(o.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: o.Certificate().Raw})
	s.set("CURL_CA_BUNDLE="+s.write("ca.pem", string(ca)), "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
	return o
}

// settingsRepo is appRepo with an app that has settings, from a server that gives these answers.
func settingsRepo(t *testing.T, answers ...http.HandlerFunc) (*sandbox, *source) {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed")
	}
	s := appRepo(t, "assets/a-1.js", "icon.svg")
	o := s.source(answers...)
	s.settingsFrom(map[string]string{"default": o.URL + "/web.json"}, map[string][]string{"default": {"https://api.example.com/v1", "wss://live.example.com"}})
	s.write("typescript/web/settings.sample.json", sampleSettings)
	s.write("typescript/web/index.html", markedPage)
	s.write(".rdk/typescript/web/index.html", markedPage)
	return s, o
}

// settingsFrom changes environments.json as rdk apply would for such a definition.
func (s *sandbox) settingsFrom(from map[string]string, allowed map[string][]string) {
	s.t.Helper()
	const p = "rdk-managed/pipeline/environments.json"
	var all map[string]any
	if err := json.Unmarshal([]byte(s.file(filepath.Join(s.repo, p))), &all); err != nil {
		s.t.Fatal(err)
	}
	all["published_apps"].([]any)[0].(map[string]any)["settings"] = schema.AppSettings{Source: from, AllowedAddresses: allowed}
	b, err := json.Marshal(all)
	if err != nil {
		s.t.Fatal(err)
	}
	s.write(p, string(b))
}

// get runs app-settings.sh, and gives the directory it wrote to.
func (s *sandbox) get(environment string) (code int, out, dir string) {
	s.t.Helper()
	dir = s.t.TempDir()
	code, out = s.run("app-settings.sh", environment, dir)
	return code, out, dir
}

func (s *sandbox) settingsLib(script string) (int, string) {
	s.t.Helper()
	s.exe("rdk-managed/pipeline/driver.sh", "#!/usr/bin/env bash\nset -euo pipefail\n"+
		"here=$(cd \"$(dirname \"$0\")\" && pwd)\n. \"$here/lib.sh\"\n. \"$here/settings-lib.sh\"\ncd \"$repo_root\"\n"+script)
	return s.run("driver.sh")
}

func TestGettingSettings(t *testing.T) {
	t.Parallel()
	s, o := settingsRepo(t, says(goodSettings))
	// Nothing of this computer is sent: not what is in a .curlrc or a .netrc.
	home := t.TempDir()
	for name, text := range map[string]string{".curlrc": "header = \"X-Secret: planted\"\n", ".netrc": "default login planted password planted\n"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.set("HOME="+home, "CURL_HOME="+home)
	code, out, dir := s.get("dev")
	if code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	mustContain(t, "output", out, "the settings of web for dev are right: "+o.URL+"/web.json\n")
	if got := s.file(filepath.Join(dir, "web.json")); got != goodCanonical {
		t.Errorf("the settings: %s", got)
	}
	var vars map[string]map[string]map[string]string
	if err := json.Unmarshal([]byte(s.file(filepath.Join(dir, "app_settings.tfvars.json"))), &vars); err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprint(vars), `map[app_settings:map[web:map[api:"https://api.example.com/v1/" beta:true limit:9.5 login.client_id:"xyz_9" login.scopes[0]:"openid" more:null]]]`; got != want {
		t.Errorf("for Terraform:\n%s\nwant\n%s", got, want)
	}
	r := o.asked[0]
	if o.count() != 1 || r.Method != "GET" || r.URL.String() != "/web.json" {
		t.Errorf("%d requests, the first %s %s", o.count(), r.Method, r.URL)
	}
	for name, value := range r.Header {
		if name != "Accept" && name != "User-Agent" || strings.Contains(fmt.Sprint(value), "planted") {
			t.Errorf("it sent %s: %q", name, value)
		}
	}
	if files, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-settings*")); len(files) != 0 {
		t.Errorf("left behind: %q", files)
	}

	// Without such an app there is nothing to get, and curl is not needed.
	plain := appRepo(t, "index.html")
	code, out, dir = plain.get("dev")
	files, _ := os.ReadDir(dir)
	if code != 0 || out != "" || len(files) != 0 || plain.log() != "" {
		t.Errorf("%d\n%s%v%s", code, out, files, plain.log())
	}
}

func TestTheSettingsOfATypeOfEnvironment(t *testing.T) {
	t.Parallel()
	s, o := settingsRepo(t, says(goodSettings))
	allowed := map[string][]string{"default": {"https://api.example.com"}, "prod": {"https://prod.example.com"}}
	s.settingsFrom(map[string]string{"default": o.URL + "/web.json", "prod": o.URL + "/prod.json"}, allowed)
	if code, out, _ := s.get("stage"); code != 0 {
		t.Errorf("%d\n%s", code, out)
	}
	code, out, _ := s.get("prod")
	if code == 0 || !strings.Contains(out, "api is an address that settings_allowed_addresses does not have") || o.asked[1].URL.Path != "/prod.json" {
		t.Errorf("%d\n%s", code, out)
	}

	for name, change := range map[string]func(){
		"no value for the type": func() { s.settingsFrom(map[string]string{"prod": o.URL}, allowed) },
		"no allowed addresses":  func() { s.settingsFrom(map[string]string{"default": o.URL}, nil) },
		"an http address":       func() { s.settingsFrom(map[string]string{"default": "http://127.0.0.1/web.json"}, allowed) },
		"an option for curl":    func() { s.settingsFrom(map[string]string{"default": "-ofile"}, allowed) },
		"an allowed wildcard": func() {
			s.settingsFrom(map[string]string{"default": o.URL}, map[string][]string{"default": {"https://*"}})
		},
	} {
		change()
		before := o.count()
		if code, out, _ := s.get("dev"); code == 0 || !strings.Contains(out, "cannot read which apps have settings") || o.count() != before {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
	}
	if code, out, _ := s.get("other"); code == 0 || !strings.Contains(out, "environment other is not in") {
		t.Errorf("%d\n%s", code, out)
	}
}

func TestSettingsThatCannotBeHad(t *testing.T) {
	t.Parallel()
	redirect := func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/other.json", http.StatusFound) }
	// The size is not known from the headers.
	endless := func(w http.ResponseWriter, _ *http.Request) {
		for range 64 {
			if _, err := w.Write([]byte(strings.Repeat(" ", 1<<16))); err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
	}
	hangUp := func(w http.ResponseWriter, _ *http.Request) {
		if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = c.Close()
		}
	}
	for name, tt := range map[string]struct {
		answers []http.HandlerFunc
		says    string // or "" if it goes well
		asked   int
	}{
		"a redirect":              {[]http.HandlerFunc{redirect, says(goodSettings)}, "the answer is a redirect (302), which rdk does not follow", 1},
		"not there":               {[]http.HandlerFunc{status(404)}, "the answer has the status 404, and not 200", 1},
		"refused":                 {[]http.HandlerFunc{status(403)}, "the status 403", 1},
		"nothing":                 {[]http.HandlerFunc{status(204)}, "the status 204", 1},
		"always broken":           {[]http.HandlerFunc{status(500)}, "the status 500", 3},
		"broken twice":            {[]http.HandlerFunc{status(503), status(429), says(goodSettings)}, "", 3},
		"hangs up once":           {[]http.HandlerFunc{hangUp, says(goodSettings)}, "", 2},
		"always hangs up":         {[]http.HandlerFunc{hangUp}, "curl: (", 3},
		"too much":                {[]http.HandlerFunc{says(`{"a": "` + strings.Repeat("x", 65536) + `"}`)}, "there is more than 64 KB", 1},
		"too much, and no size":   {[]http.HandlerFunc{endless}, "there is more than 64 KB", 1},
		"as much as there can be": {[]http.HandlerFunc{says(goodSettings + strings.Repeat(" ", 65536-len(goodSettings)))}, "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, o := settingsRepo(t, tt.answers...)
			code, out, dir := s.get("dev")
			if (code == 0) != (tt.says == "") || !strings.Contains(out, tt.says) || o.count() != tt.asked {
				t.Errorf("%d, asked %d times, want %d:\n%s", code, o.count(), tt.asked, out)
			}
			if tt.says != "" {
				mustContain(t, "output", out, "error: could not get the settings of web for dev from "+o.URL+"/web.json: ", "Nothing was changed", "error: there are no settings to use in dev for: web")
				if _, err := os.Stat(filepath.Join(dir, "app_settings.tfvars.json")); err == nil {
					t.Error("there is a file for Terraform")
				}
			}
		})
	}
}

// Another certificate than one that curl trusts is refused.
func TestSettingsFromAServerThatNobodyVouchesFor(t *testing.T) {
	t.Parallel()
	s, o := settingsRepo(t, says(goodSettings))
	s.set("CURL_CA_BUNDLE=" + s.write("none.pem", ""))
	if code, out, _ := s.get("dev"); code == 0 || o.count() != 0 {
		t.Errorf("%d, asked %d times\n%s", code, o.count(), out)
	}
}

// One that says nothing is given up after ten seconds, each time.
func TestSettingsThatTakeTooLong(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	s, o := settingsRepo(t, func(http.ResponseWriter, *http.Request) { <-done })
	defer close(done)
	began := time.Now()
	code, out, _ := s.get("dev")
	if took := time.Since(began); code == 0 || !strings.Contains(out, "timed out") || o.count() != 3 || took < 29*time.Second || took > 60*time.Second {
		t.Errorf("%d after %s, asked %d times\n%s", code, took, o.count(), out)
	}
}

// check runs the rules for settings, as app-settings.sh does, on one answer.
func (s *sandbox) check(settings, sample string, allowed ...string) string {
	s.t.Helper()
	if allowed == nil {
		allowed = []string{"https://api.example.com"}
	}
	list, _ := json.Marshal(allowed)
	s.write("got.json", settings)
	s.write("sample.json", sample)
	s.write("allowed.json", string(list))
	code, out := s.settingsLib("canonical got.json >canonical.json || { echo 'not an object'; exit 0; }\nsettings_problems canonical.json sample.json \"$(cat allowed.json)\"\n")
	if code != 0 {
		s.t.Errorf("%d for %q\n%s", code, settings, out)
	}
	return strings.TrimSuffix(out, "\n")
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOnlyAnObjectIsSettings(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	for _, bad := range []string{"", " ", "[]", `"a"`, "1", "null", "true", "{} {}", "{", `{"a": 1`, "<!doctype html>", "{'a': 1}", `{"a": NaN,}`, strings.Repeat("[", 20000)} {
		if got := s.check(bad, "{}"); got != "not an object" {
			t.Errorf("%.40q: %q", bad, got)
		}
	}
	// So deep that a check that goes down by itself would take for ever.
	for _, good := range []string{"{}", " {\"a\": 1}\n", `{"a":` + strings.Repeat("[", 200) + strings.Repeat("]", 200) + "}"} {
		if got := s.check(good, "{}"); got != "" {
			t.Errorf("%.40q: %q", good, got)
		}
	}
	began := time.Now()
	for _, levels := range []int{300, 9000} {
		if got := s.check(`{"a":`+strings.Repeat("[", levels)+strings.Repeat("]", levels)+"}", "{}"); got != "not an object" {
			t.Errorf("%d levels: %.100q", levels, got)
		}
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("something very deep takes %s", took)
	}
}

func TestTheAddressesInSettings(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	allowed := []string{"https://api.example.com/v1", "https://login.example.com", "wss://live.example.com:8443/a/", "https://port.example.com:443"}
	const plain, listed = "f is not a plain https or wss address", "f is an address that settings_allowed_addresses does not have"
	want := map[string]string{
		// Under an allowed one.
		"https://api.example.com/v1": "", "https://api.example.com/v1/": "", "https://api.example.com/v1/a/b": "", "https://api.example.com:443/v1": "",
		"https://login.example.com": "", "https://login.example.com/": "", "https://login.example.com/x": "", "https://port.example.com/x": "",
		"wss://live.example.com:8443/a": "", "wss://live.example.com:8443/a/b": "",
		// Beside it.
		"https://api.example.com": listed, "https://api.example.com/": listed, "https://api.example.com/v10": listed, "https://api.example.com/v1.x": listed, "https://api.example.com/V1": listed, "https://api.example.com/v2": listed,
		"https://api.example.com:8443/v1": listed, "wss://api.example.com/v1": listed, "https://live.example.com:8443/a": listed, "wss://live.example.com/a": listed, "wss://live.example.com:8443/": listed,
		"https://login.example.com.evil.example": listed, "https://xlogin.example.com": listed, "https://evil.example/login.example.com": listed, "https://a.login.example.com": listed,
		// Not one that every program reads in the same way.
		"http://login.example.com": plain, "ws://live.example.com": plain, "HTTPS://login.example.com": plain, "https://LOGIN.example.com": plain, "ftp://a": plain, "javascript://login.example.com": plain,
		"https://login.example.com?a": plain, "https://login.example.com/?a": plain, "https://login.example.com/#a": plain, "https://me@login.example.com": plain, "https://login.example.com@evil.example": plain, "https://me:pw@login.example.com/": plain,
		`https://login.example.com\@evil.example`: plain, `https:\\login.example.com`: plain, `\\login.example.com`: plain, `/\login.example.com`: plain,
		"https://login.example.com/../x": plain, "https://login.example.com/a/..": plain, "https://login.example.com/./x": plain, "https://login.example.com/%2e%2e/x": plain, "https://login.example.com/a%2fb": plain, "https://login.example.com//x": plain,
		"https://login.example.com/ x": plain, "https://login.example.com/x\n": plain, " https://login.example.com": plain, "ht\ntps://login.example.com": plain, "https://login.example.com\u0000": plain, "https://login.example.com/é": plain, "https://lоgin.example.com": plain,
		"https://": plain, "https:///x": plain, "https://login.example.com.": plain, "https://*.example.com": plain, "https://[::1]/": plain, "https://login.example.com:0443": plain, "https://login.example.com:": plain, "https://login.example.com https://evil.example": plain, "see https://login.example.com": plain,
		"https://login.example.com;script-src": plain, "https://login.example.com'": plain, "https://login.example.com/\"><script>": plain, "https://login.example.com/" + strings.Repeat("x", 1024): plain,
		"//evil.example": plain, "//login.example.com": plain, "\t//evil.example": plain, "/\t/evil.example": plain, "https:evil.example": plain, "https:/evil.example": plain,
		"javascript:alert(1)": plain, "JavaScript:alert(1)": plain, " javascript:x": plain, "java\nscript:x": plain, "\u0001javascript:x": plain, "data:text/html,x": plain, "DATA:x": plain, "vbscript:x": plain, "blob:x": plain,
		// No address.
		"": "", "a": "", "/v1/x": "", "/": "", "login.example.com": "", "a: b": "", "metadata:x": "", "abc_1": "", "me@example.com": "", "10:30": "", "a//b": "",
	}
	var texts []string
	for text := range want {
		texts = append(texts, text)
	}
	slices.Sort(texts)
	// Five are shown of one answer, and each run takes a moment, so all are asked at once.
	fields := map[string]string{}
	for i, text := range texts {
		fields[fmt.Sprintf("f%03d", i)] = text
	}
	s.write("all.json", jsonText(t, fields))
	s.write("allowed.json", jsonText(t, allowed))
	code, out := s.settingsLib(`jq -r --argjson allowed "$(cat allowed.json)" "$settings_defs"'bad_addresses($allowed)' all.json` + "\n")
	if code != 0 {
		t.Fatal(out)
	}
	got := map[string]string{}
	for line := range strings.Lines(out) {
		field, what, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		got[fields[field]] = "f " + what
	}
	for _, text := range texts {
		if got[text] != want[text] {
			t.Errorf("%q: %q, want %q", text, got[text], want[text])
		}
	}

	// Wherever it is, and however it is written in JSON.
	for settings, says := range map[string]string{
		`{"a": {"b": ["x", {"c": "https:\/\/evil.example"}]}}`:         "a.b[1].c is an address that settings_allowed_addresses does not have",
		`{"a": "\u0068ttps://evil.example"}`:                           "a is an address that settings_allowed_addresses does not have",
		`{"a": 1, "a": "https://evil.example"}`:                        "a is an address that settings_allowed_addresses does not have",
		`{"https://api.example.com": 1}`:                               `the name of the field ["https://api.example.com"] has an address in it`,
		`{"a": {"javascript:x": {"b": 1}}}`:                            `the name of the field a["javascript:x"] has an address in it`,
		`{"a": "https://api.example.com", "b": ["//api.example.com"]}`: "b[0] is not a plain https or wss address",
	} {
		if got := s.check(settings, "{}"); got != says {
			t.Errorf("%s: %q, want %q", settings, got, says)
		}
	}
	// No more than five, and their number.
	if got := s.check(`{"a": ["data:1","data:2","data:3","data:4","data:5","data:6","data:7"]}`, "{}"); strings.Count(got, "\n") != 5 || !strings.HasSuffix(got, "\nand 2 more") {
		t.Error(got)
	}
}

// rdk apply and the pipeline take the same addresses for plain, or one of them would accept what
// the other refuses in the middle of a deployment.
func TestAPlainAddressIsTheSameForBoth(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	addresses := []string{}
	for _, scheme := range []string{"https://", "wss://", "http://", "https:/", "HTTPS://", ""} {
		for _, host := range []string{"a", "a.example.com", "a-b.example.com", "-a.example.com", "a-.example.com", "a..example.com", "a.example.com.", "A.example.com", "a_b.example.com", "*.example.com", "u@a.example.com", "127.0.0.1", "[::1]", "", "é.example.com"} {
			for _, rest := range []string{"", "/", "/a", "/a/", "/a//b", "/a/../b", "/..", "/.", "/.a", "/...", "/a.b_c~d@e+f=g-h", "/%41", "/a b", "/a?b", "/a#b", `/a\b`, "/é", "/a\n", ":443", ":443/a", ":0", ":", ":65535", ":123456"} {
				addresses = append(addresses, scheme+host+rest)
			}
		}
	}
	addresses = append(addresses, "https://a.example.com/"+strings.Repeat("x", 1002), "https://a.example.com/"+strings.Repeat("x", 1003))
	s.write("all.json", jsonText(t, addresses))
	code, out := s.settingsLib(`jq -c "$settings_defs"'map(plain)' all.json` + "\n")
	var got []bool
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || len(got) != len(addresses) {
		t.Fatal(code, err, out)
	}
	good := 0
	for i, address := range addresses {
		wrong := typescript.New().Schema().Validate(map[string]any{"name": "web", "bucket": "files", "settings_source": "https://a.example.com", "settings_allowed_addresses": []string{address}})
		// The field has the limit for the length.
		if want := wrong == nil && len(address) <= 1024; got[i] != want {
			t.Errorf("%.80q: %v in the pipeline, and %v in rdk apply", address, got[i], want)
		} else if want {
			good++
		}
	}
	if good < 50 {
		t.Errorf("only %d are plain", good)
	}
}

func TestSettingsHaveWhatTheSampleHas(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	const example = `{"text": "a", "number": 1, "flag": true, "nothing": null, "one": {"two": {"three": "x"}}, "list": ["a"], "any": [], "site": "https://sample.example.com", "sites": ["wss://sample.example.com/a"], "rows": [{"id": 1, "kind": "a"}, "b"]}`
	good := map[string]any{"text": "", "number": 0, "flag": false, "nothing": nil, "one": map[string]any{"two": map[string]any{"three": ""}}, "list": []any{}, "any": []any{1, "a"}, "site": "https://api.example.com", "sites": []any{"https://api.example.com"}, "rows": []any{"x", map[string]any{"id": 2, "kind": "b", "more": 1}}, "extra": 1}
	if got := s.check(jsonText(t, good), example); got != "" {
		t.Errorf("%q", got)
	}
	for field, cases := range map[string][]struct {
		value any
		says  string
	}{
		"text":    {{1, "text is a number, and in the sample it is a text"}, {nil, "text is null, and in the sample it is a text"}},
		"number":  {{"1", "number is a text, and in the sample it is a number"}},
		"flag":    {{0, "flag is a number, and in the sample it is true or false"}},
		"site":    {{"evil.example", "site is no address, and in the sample it is one"}, {"", "site is no address, and in the sample it is one"}},
		"sites":   {{[]any{"https://api.example.com", "evil.example"}, "sites[1] is no address, and in the sample it is one"}},
		"nothing": {{"x", "nothing is a text, and in the sample it is null"}},
		"one": {{[]any{}, "one is a list, and in the sample it is an object"}, {map[string]any{}, "one.two is not there, and the sample has it"},
			{map[string]any{"two": map[string]any{"three": 3}}, "one.two.three is a number, and in the sample it is a text"}},
		"list": {{"a", "list is a text, and in the sample it is a list"}, {[]any{"a", 1}, "list[1] is a number, and in the sample it is a text"}, {[]any{[]any{"a"}}, "list[0] is a list, and in the sample it is a text"}},
		"rows": {{[]any{1}, "rows[0] is a number, and in the sample it is an object"}, {[]any{"b", map[string]any{"id": 1}}, "rows[1].kind is not there, and the sample has it"}},
	} {
		for _, c := range cases {
			bad := map[string]any{}
			for k, v := range good {
				bad[k] = v
			}
			bad[field] = c.value
			if got := s.check(jsonText(t, bad), example); got != c.says {
				t.Errorf("%s: %q, want %q", field, got, c.says)
			}
		}
		less := map[string]any{}
		for k, v := range good {
			if k != field {
				less[k] = v
			}
		}
		if got, want := s.check(jsonText(t, less), example), field+" is not there, and the sample has it"; got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// Whatever somebody puts at the address, it can do nothing in a log, and nothing of a value is
// shown when settings are refused.
func TestSettingsGiveNoCommands(t *testing.T) {
	t.Parallel()
	const odd = "\n::add-mask::x\r\x1b[31m##[error]x`@everyone`\u202e\U0001f600é %0A\x7f"
	evil := jsonText(t, map[string]any{odd: "https://evil.example/planted", "api": "https://secret.example/planted" + odd, "login": odd, "x": map[string]any{odd: 1}})
	quiet := func(what, out string) {
		t.Helper()
		for line := range strings.Lines(out) {
			if text := strings.TrimSuffix(line, "\n"); strings.HasPrefix(strings.TrimSpace(text), "::") && !regexp.MustCompile(`^::(error|warning|notice)::`).MatchString(text) || strings.Contains(text, "##[") {
				t.Errorf("%s: a command: %q", what, text)
			}
		}
		if regexp.MustCompile(`[^ -~\n]`).MatchString(out) || strings.Contains(out, "planted") {
			t.Errorf("%s: %q", what, out)
		}
	}
	for _, pipeline := range []string{"true", ""} {
		s, _ := settingsRepo(t, says(evil))
		s.set("GITHUB_ACTIONS=" + pipeline)
		code, out, _ := s.get("dev")
		if code == 0 {
			t.Error(out)
		}
		quiet("the refusal", out)
		mustContain(t, "the refusal", out, "api is not a plain https or wss address", `\n::add-mask::x\r\u001b[31m#`)
		if lines := strings.Count(out, "\n"); pipeline == "true" && lines != 2 {
			t.Errorf("%d lines:\n%s", lines, out)
		}
	}

	// The same in fields that are right.
	fine := jsonText(t, map[string]any{odd: odd, "api": "https://api.example.com/v1", "login": map[string]any{"client_id": odd, "scopes": []any{}}, "limit": 1, "beta": true})
	s, _ := settingsRepo(t, says(fine))
	code, out, dir := s.get("dev")
	if code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	quiet("what is said", out)
	quiet("for Terraform", s.file(filepath.Join(dir, "app_settings.tfvars.json")))
	after := s.file(filepath.Join(dir, "app_settings.tfvars.json"))
	plan := s.write("plan.json", `{"resource_changes": [{"address": "terraform_data.app_settings_web", "type": "terraform_data", "change": {"actions": ["create"], "before": null, "after": {"input": `+jsonText(t, map[string]string{odd: odd, "a": after})+`}}}]}`)
	code, out = s.run("plan-summary.sh", "dev", "false", plan)
	if code != 0 {
		t.Errorf("%d\n%s", code, out)
	}
	quiet("the summary", out)
	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "- added") && strings.Count(line, "`") != 4 {
			t.Errorf("Markdown can get out: %q", line)
		}
	}
	// Two names that differ never look the same.
	_, out = s.settingsLib(`jq -n -c "$settings_defs"'{"a.b": 1, "a": {"b": 1, "[0]": 1, "\n": 1, "\\n": 1}, "": 1, "a[0]": 1} | values_by_name | length'` + "\n")
	if out != "7\n" {
		t.Error(out)
	}
}

// fill gives the page that is published with these settings, or what is wrong with it.
func (s *sandbox) fill(page, settings string) (filled, wrong string) {
	s.t.Helper()
	s.write("page.html", page)
	s.write("settings.json", settings)
	code, out := s.settingsLib("mark_problems page.html settings.json\n")
	if code != 0 || out != "" {
		return "", strings.TrimSuffix(out, "\n")
	}
	if code, out = s.settingsLib("filled_page page.html settings.json /settings.0123.json\n"); code != 0 {
		s.t.Error(out)
	}
	return out, ""
}

func TestTheMarksInThePage(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	const settings = `{"url": "https://api.example.com/v1/x", "port": "wss://live.example.com:8443/a", "id": "ap-southeast-2_aB.9", "none": "", "space": "a b", "quote": "\"", "semi": "a;b", "é": "x",
		"list": ["https://a.example.com/x", "b", "https://a.example.com/y", "b"], "empty": [], "mixed": ["a", 1], "odd": ["a", "b c"], "deep": {"er": {"a-b_1": "yes"}}, "number": 1, "flag": true, "null": null}`
	for page, want := range map[string]string{
		"{{settings_file}}":   "/settings.0123.json",
		"{{settings.url}}":    "https://api.example.com",
		"{{settings.port}}":   "wss://live.example.com:8443",
		"{{settings.id}}":     "ap-southeast-2_aB.9",
		"a{{settings.none}}b": "ab",
		"{{settings.list}}":   "https://a.example.com b",
		"{{settings.empty}}":  "",
		"{{settings.deep.er.a-b_1}} {{settings_file}}{{settings_file}}": "yes /settings.0123.json/settings.0123.json",
		"\n\n<é> $& \\1 %s {x} }}\n\n":                                  "\n\n<é> $& \\1 %s {x} }}\n\n",
	} {
		if got, wrong := s.fill(page, settings); got != want || wrong != "" {
			t.Errorf("%q: %q (%s), want %q", page, got, wrong, want)
		}
	}
	for page, want := range map[string]string{
		"{{settings.nope}}":        "{{settings.nope}} cannot be filled in: there is no such field",
		"{{settings.url.x}}":       "{{settings.url.x}} cannot be filled in: there is no such field",
		"{{settings.list.0}}":      "{{settings.list.0}} cannot be filled in: there is no such field",
		"{{settings.deep}}":        "{{settings.deep}} cannot be filled in: it is neither a text nor a list of texts",
		"{{settings.number}}":      "{{settings.number}} cannot be filled in: it is neither a text nor a list of texts",
		"{{settings.flag}}":        "{{settings.flag}} cannot be filled in: it is neither a text nor a list of texts",
		"{{settings.null}}":        "{{settings.null}} cannot be filled in: it is neither a text nor a list of texts",
		"{{settings.mixed}}":       "{{settings.mixed}} cannot be filled in: it is neither a text nor a list of texts",
		"{{settings.space}}":       "{{settings.space}} cannot be filled in: it has text that is no address, and has something else than letters, digits and . - _",
		"{{settings.quote}}":       "{{settings.quote}} cannot be filled in: it has text that is no address, and has something else than letters, digits and . - _",
		"{{settings.semi}}":        "{{settings.semi}} cannot be filled in: it has text that is no address, and has something else than letters, digits and . - _",
		"{{settings.odd}}":         "{{settings.odd}} cannot be filled in: it has text that is no address, and has something else than letters, digits and . - _",
		"é{{ settings.url }}":      "this is no mark of rdk's: {{ settings.url }}.",
		"{{settings}}":             "this is no mark of rdk's: {{settings}}.",
		"{{settings.é}}":           "this is no mark of rdk's: {{settings.\\u00e9}}.",
		"{{settings_files}}":       "this is no mark of rdk's: {{settings_files}}.",
		"{{SETTINGS_FILE}}":        "this is no mark of rdk's: {{SETTINGS_FILE}}.",
		"{{name}} {{settings.id}}": "this is no mark of rdk's: {{name}} .",
		"{{\n::error::x":           "this is no mark of rdk's: {{\\u000a::error::x.",
	} {
		if _, wrong := s.fill(page, settings); !strings.HasPrefix(wrong, want) || strings.Contains(wrong, "\n") {
			t.Errorf("%q: %q, want %q", page, wrong, want)
		}
	}
	// Without settings, only what would be a mark for them is wrong.
	s.write("page.html", "{{settings_file}} {{name}} {{settings.a}} {{settings.a}} {{settings x")
	if _, out := s.settingsLib("mark_problems page.html\n"); strings.Count(out, "\n") != 3 || strings.Contains(out, "name") || !strings.Contains(out, "nothing fills in {{settings_file}}, as the definition has no settings_source\n") {
		t.Error(out)
	}
}

func TestPublishAnAppWithSettings(t *testing.T) {
	t.Parallel()
	s, o := settingsRepo(t, says(goodSettings), says(`{"api": "https://api.example.com/v1", "login": {"client_id": "b", "scopes": []}, "limit": 1, "beta": true}`))
	code, out := s.run("publish.sh", "dev")
	if code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	order := s.puts()
	if len(order) != 4 || order[0] != "assets/a-1.js" || !regexp.MustCompile(`^settings\.[0-9a-f]{16}\.json$`).MatchString(order[1]) || order[2] != "icon.svg" || order[3] != "index.html" {
		t.Fatalf("uploaded in this order: %q", order)
	}
	file := s.objects()[order[1]]
	if file.Text != strings.TrimSuffix(goodCanonical, "\n") || file.Cache != forEver || file.Type != "application/json" {
		t.Errorf("%+v", file)
	}
	page := s.objects()["index.html"]
	if want := "<meta name=\"settings\" content=\"/" + order[1] + "\" />\n<meta http-equiv=\"Content-Security-Policy\" content=\"connect-src 'self' https://api.example.com\" />\n<p>openid ü $& \\1</p>"; page.Text != want || page.Cache != noCache || page.Type != "text/html; charset=utf-8" {
		t.Errorf("%+v, want %s", page, want)
	}
	mustContain(t, "output", out, "published web to dev: 4 files\n")
	if s.file(filepath.Join(s.repo, ".rdk/typescript/web/index.html")) != markedPage {
		t.Error("the build was changed")
	}

	// Others have another name, and the first are an old file then.
	if code, out := s.run("publish.sh", "dev"); code != 0 || !strings.Contains(out, "1 marked") {
		t.Fatalf("%d\n%s", code, out)
	}
	if o.count() != 2 {
		t.Errorf("asked %d times", o.count())
	}
	later := s.puts()[5]
	if later == order[1] {
		t.Errorf("both are %s", later)
	}
	s.wantObjects("the second time", rdkMark, "assets/a-1.js", "icon.svg", "index.html", order[1], later, replaced(order[1], 0))
	s.onlyAllowedCalls()
}

func TestWhatStopsPublishingSettings(t *testing.T) {
	t.Parallel()
	given := func(s *sandbox, text string) []string {
		dir := s.t.TempDir()
		if text != "" {
			if err := os.WriteFile(filepath.Join(dir, "web.json"), []byte(text), 0o644); err != nil {
				s.t.Fatal(err)
			}
		}
		return []string{"dev", "--settings", dir}
	}
	for name, tt := range map[string]struct {
		change func(s *sandbox) []string
		says   string
	}{
		"settings that are wrong": {func(s *sandbox) []string {
			s.write("typescript/web/settings.sample.json", `{"other": 1}`)
			return []string{"dev"}
		}, "other is not there, and the sample has it"},
		"no sample": {func(s *sandbox) []string {
			_ = os.Remove(filepath.Join(s.repo, "typescript/web/settings.sample.json"))
			return []string{"dev"}
		}, "there is no file typescript/web/settings.sample.json: write one"},
		"a sample that is a link": {func(s *sandbox) []string {
			_ = os.Rename(filepath.Join(s.repo, "typescript/web/settings.sample.json"), filepath.Join(s.repo, "x.json"))
			_ = os.Symlink("../../x.json", filepath.Join(s.repo, "typescript/web/settings.sample.json"))
			return []string{"dev"}
		}, "there is no file typescript/web/settings.sample.json"},
		"a sample that is a list": {func(s *sandbox) []string {
			s.write("typescript/web/settings.sample.json", `[]`)
			return []string{"dev"}
		}, "typescript/web/settings.sample.json is not one JSON object"},
		"a mark that cannot be filled in": {func(s *sandbox) []string {
			s.write("typescript/web/index.html", "{{settings.limit}}")
			return []string{"dev"}
		}, "typescript/web/index.html cannot be filled in with the settings for dev"},
		"a mark that only the build has": {func(s *sandbox) []string {
			s.write(".rdk/typescript/web/index.html", "{{settings.limit}}")
			return []string{"dev"}
		}, "the index.html that was built of web cannot be filled in"},
		"a built file with such a name": {func(s *sandbox) []string {
			s.write(".rdk/typescript/web/settings.x.json", "{}")
			return []string{"dev"}
		}, "has a file settings.*.json"},
		"a directory without them":  {func(s *sandbox) []string { return given(s, "") }, "there are no settings of web that app-settings.sh made"},
		"settings of somebody else": {func(s *sandbox) []string { return given(s, goodSettings) }, "there are no settings of web that app-settings.sh made"},
		"no such directory":         {func(*sandbox) []string { return []string{"dev", "--settings", "/nowhere"} }, "usage: "},
		"no directory":              {func(*sandbox) []string { return []string{"dev", "--settings"} }, "usage: "},
	} {
		s, _ := settingsRepo(t, says(goodSettings))
		if code, out := s.run("publish.sh", tt.change(s)...); code == 0 || !strings.Contains(out, tt.says) || strings.Contains(s.log(), "s3api") {
			t.Errorf("%s: %d\n%s%s", name, code, out, s.log())
		}
	}
	// If the settings cannot be uploaded, the page is not either.
	s, _ := settingsRepo(t, says(goodSettings))
	s.set("FAKE_REFUSED=--key settings.", "FAKE_CODE=InternalError")
	if code, out := s.run("publish.sh", "dev"); code == 0 || !strings.Contains(out, "index.html was not changed") {
		t.Errorf("%d\n%s", code, out)
	}
	s.wantObjects("after a failure", rdkMark, "assets/a-1.js")
}

func TestApplyPublishesTheSettingsThatWerePlanned(t *testing.T) {
	t.Parallel()
	// A second answer would be another one.
	s, o := settingsRepo(t, says(goodSettings), says(`{}`))
	s.set("GITHUB_ACTIONS=true")
	s.set("FAKE_PLAN_JSON=" + s.write("plan.json", settingsPlan(`"update"`, `{"input": {"api": "\"https://old.example.com\"", "beta": "true"}}`, `{"input": {"api": "\"https://api.example.com/v1/\"", "beta": "true"}}`)))
	code, out := s.run("apply.sh", "dev")
	if code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	if o.count() != 1 {
		t.Errorf("asked %d times", o.count())
	}
	vars := regexp.MustCompile(`-var-file=environments/dev\.tfvars\.json -var-file=\S+/rdk-deployment-dev\.tfvars\.json -var-file=(\S+)/app_settings\.tfvars\.json -out=`).FindStringSubmatch(s.log())
	if vars == nil {
		t.Fatalf("Terraform does not get the settings:\n%s", s.log())
	}
	if _, err := os.Stat(vars[1]); err == nil {
		t.Error("the directory is still there")
	}
	mustContain(t, "the variables", s.file(s.calls+".vars"), `"login.client_id": "\"xyz_9\""`)
	mustContain(t, "output", out, "The settings of `web` change:\n\n- changed `api` from `\"https://old.example.com\"` to `\"https://api.example.com/v1/\"`\n")
	if i := slices.IndexFunc(s.puts(), func(f string) bool { return strings.HasPrefix(f, "settings.") }); i < 0 || s.objects()[s.puts()[i]].Text+"\n" != goodCanonical {
		t.Errorf("published: %q", s.puts())
	}
}

// Settings that cannot be used stop everything before Terraform is asked for anything.
func TestSettingsAreCheckedBeforeTerraform(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]http.HandlerFunc{"not there": status(404), "wrong": says(`{}`)} {
		for _, script := range []string{"plan.sh", "apply.sh"} {
			s, _ := settingsRepo(t, answer)
			s.set("GITHUB_ACTIONS=true")
			code, out := s.run(script, "dev")
			if code == 0 || !strings.Contains(out, "::error::there are no settings to use in dev for: web") || s.log() != "" {
				t.Errorf("%s, %s: %d\n%s%s", name, script, code, out, s.log())
			}
			if files, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-*ettings*")); len(files) != 0 {
				t.Errorf("left behind: %q", files)
			}
		}
	}
	s, _ := settingsRepo(t, says(goodSettings))
	s.set("GITHUB_ACTIONS=true")
	if err := testfile.Write(filepath.Join(s.bin, "aws"), []byte(fakeAWS), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out := s.run("plan.sh", "dev"); code != 0 || !strings.Contains(s.log(), "/app_settings.tfvars.json -out=") {
		t.Errorf("%d\n%s%s", code, out, s.log())
	}
}

func settingsPlan(actions, before, after string) string {
	return `{"format_version": "1.2", "resource_changes": [{"address": "terraform_data.app_settings_web", "mode": "managed", "type": "terraform_data", "name": "app_settings_web", "change": {"actions": [` + actions + `], "before": ` + before + `, "after": ` + after + `}}]}`
}

func TestThePlanSaysWhatSettingsChange(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	for name, tt := range map[string]struct{ actions, before, after, want string }{
		"the first": {`"create"`, `null`, `{"input": {"a": "1"}}`, "\nThe settings of `web` change:\n\n- added `a`: `1`\n"},
		"others": {`"update"`, `{"input": {"a": "1", "b": "2", "c": "3"}}`, `{"input": {"b": "2", "c": "4", "d": "5"}}`,
			"\nThe settings of `web` change:\n\n- removed `a`, which was `1`\n- changed `c` from `3` to `4`\n- added `d`: `5`\n"},
		"the first of an app that was there": {`"update"`, `{"input": null}`, `{"input": {"a": "1"}}`, "- added `a`: `1`\n"},
		"without the variables":              {`"create"`, `null`, `{"input": null}`, ""},
		"gone":                               {`"delete"`, `{"input": {"a": "1"}}`, `null`, "\nThe settings of `web` are not kept any more, as the definition names none.\n"},
		"no change":                          {`"no-op"`, `{"input": {"a": "1"}}`, `{"input": {"a": "1"}}`, ""},
	} {
		plan := s.write("plan.json", settingsPlan(tt.actions, tt.before, tt.after))
		code, out := s.run("plan-summary.sh", "dev", "false", plan)
		if code != 0 || !strings.Contains(out, tt.want) || (tt.want == "") != !strings.Contains(out, "The settings of") {
			t.Errorf("%s: %d\n%s\nwant\n%s", name, code, out, tt.want)
		}
		// No alarm, and nothing that stops a deployment, when an app or its settings go.
		mustNotContain(t, name, out, "**Warning:**")
		if said := strings.Contains(out, "- `terraform_data.app_settings_web` ("); said != (name != "no change") || said && !strings.Contains(out, "), where rdk keeps the last settings of an app\n") {
			t.Errorf("%s:\n%s", name, out)
		}
		if code, out := s.run("check-deletions.sh", "dev", plan); code != 0 {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
	}
	// A comment has a limit, whatever is in the settings.
	many := map[string]string{}
	for i := range 3000 {
		many[fmt.Sprintf("f%04d", i)] = strings.Repeat("`x", 300)
	}
	var changes []string
	for range 20 {
		changes = append(changes, strings.TrimSuffix(strings.TrimPrefix(settingsPlan(`"create"`, "null", `{"input": `+jsonText(t, many)+`}`), `{"format_version": "1.2", "resource_changes": [`), "]}"))
	}
	code, out := s.run("plan-summary.sh", "dev", "false", s.write("plan.json", `{"resource_changes": [`+strings.Join(changes, ",")+`]}`))
	if code != 0 || len(out) > 40000 || !strings.Contains(out, "- and more\n") || !strings.Contains(out, "- and 2950 more\n") {
		t.Errorf("%d, %d characters\n%.3000s", code, len(out), out)
	}
}

// A build has to leave each mark as often as the page has it.
func TestMarksThatABuildLost(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	const a, b = "{{settings.a}}", "{{settings_file}}"
	for name, tt := range map[string]struct{ page, built, want string }{
		"none":            {"x", "x", ""},
		"all there":       {a + " " + a + b, b + a + a, ""},
		"more than there": {a, a + a, ""},
		"one is gone":     {a + b, b, a},
		"one of two":      {a + " " + a, a, a},
		"both":            {a + b, "", a + "\n" + b},
	} {
		s.write("page.html", tt.page)
		s.write("built.html", tt.built)
		if code, out := s.settingsLib("lost_marks page.html built.html\n"); code != 0 || strings.TrimSuffix(out, "\n") != tt.want {
			t.Errorf("%s: %d %q", name, code, out)
		}
	}
}
