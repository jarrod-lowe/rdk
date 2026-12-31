package cdn

import (
	"encoding/json"
	"io/fs"
	"os/exec"
	"strings"
	"testing"
)

// functionOfPaths is node, and the code that it is to run.
func functionOfPaths(t *testing.T) (node, code string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node is not installed, and what a visitor gets must not pass without a test of it")
	}
	b, err := fs.ReadFile(New().ModuleFS(), "paths.js")
	if err != nil {
		t.Fatal(err)
	}
	return node, string(b)
}

// The code that answers for a path runs in CloudFront. This runs it in node, with the line that
// the module puts before it. No path may come to the bucket as an empty key, as S3 then lists the
// files, which the CDN is allowed to do.
func TestPaths(t *testing.T) {
	t.Parallel()
	node, code := functionOfPaths(t)
	const start = "/index.html"
	// Each path, and what it is with unknown_paths: start-page and not-found.
	rows := [][3]string{
		{"/", start, start},
		{"/index.html", start, start},
		{"/app.123.js", "/app.123.js", "/app.123.js"},
		{"/assets/app.123.js", "/assets/app.123.js", "/assets/app.123.js"},
		{"/inbox/42", start, "/inbox/42"},
		{"/inbox", start, "/inbox"},
		{"/user/jane.doe", "/user/jane.doe", "/user/jane.doe"},
		{"/v1.2/inbox", start, "/v1.2/inbox"},
		{"/docs/", start, "/docs/"},
		{"/v1.2/", start, "/v1.2/"},
		{"/.well-known/security.txt", "/.well-known/security.txt", "/.well-known/security.txt"},
		{"/.well-known/thing", start, "/.well-known/thing"},
		// An encoded dot is a dot, and an encoded slash is one, as S3 has it.
		{"/user/jane%2Edoe", "/user/jane%2Edoe", "/user/jane%2Edoe"},
		{"/user/jane%2edoe", "/user/jane%2edoe", "/user/jane%2edoe"},
		{"/v1.2%2Finbox", start, "/v1.2%2Finbox"},
		{"/a%2fapp.js", "/a%2fapp.js", "/a%2fapp.js"},
		{"/100%", start, "/100%"}, // not a valid encoding, which must not stop the function
		{"/inbox//42", start, "/inbox//42"},
		{"//app.js", "//app.js", "//app.js"},
		// All of these are nothing, or could be to something on the way to S3.
		{"", start, start},
		{"//", start, start},
		{"///", start, start},
		{"/.", start, start},
		{"/./", start, start},
		{"/..", start, start},
		{"/../", start, start},
		{"/%2E", start, start},
		{"/%2e%2E/", start, start},
		{"/%2F", start, start},
		{"/a/..", start, start},
		{"/a/../", start, start},
		{"/a/b/../..", start, start},
		{"/a/%2e%2e", start, start},
		{"/../../a.js", "/../../a.js", "/../../a.js"},
	}
	// A site without a name answers at any host. One with a name does the same at its name.
	for _, name := range []string{"", "app.example.com"} {
		pathsAt(t, node, code, name, rows)
	}
}

func pathsAt(t *testing.T, node, code, name string, rows [][3]string) {
	t.Helper()
	for i, startPage := range []string{"true", "false"} {
		in, _ := json.Marshal(rows)
		script := "const startPage = " + startPage + ";\nconst ownName = '" + name + "';\n" + code + `
const rows = ` + string(in) + `;
console.log(JSON.stringify(rows.map(r => {
  const event = {request: {method: 'GET', uri: r[0], querystring: {'list-type': {value: '2'}}, headers: ownName ? {host: {value: 'app.EXAMPLE.com'}} : {}}};
  const out = handler(event);
  if (out !== event.request) throw new Error('not the request');
  return out.uri;
})));`
		out, err := exec.Command(node, "-e", script).CombinedOutput()
		var got []string
		if err != nil || json.Unmarshal(out, &got) != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for j, r := range rows {
			if got[j] != r[1+i] {
				t.Errorf("at %q, with startPage %s, %q is %q, want %q", name, startPage, r[0], got[j], r[1+i])
			}
			if strings.Trim(got[j], "/") == "" {
				t.Errorf("%q comes to S3 with no name of a file", r[0])
			}
		}
	}
}

// A site with a name sends every other host to that name, with the same path and query. Nothing in a
// request may lead anywhere else, or put a second header in the answer.
func TestAnotherAddressRedirectsToTheName(t *testing.T) {
	t.Parallel()
	node, code := functionOfPaths(t)
	const cdn, name = "d111111abcdef8.cloudfront.net", "app.example.com"
	type request struct {
		Host  string
		URI   string
		Query *string // nil without a ?
		To    string  // the path and query that it goes to
	}
	query := func(s string) *string { return &s }
	rows := []request{
		{cdn, "/", nil, "/"},
		{cdn, "/inbox", query("x=1"), "/inbox?x=1"},
		{cdn, "/index.html", nil, "/index.html"},
		{cdn, "/app.123.js", nil, "/app.123.js"},
		// The query comes back as it was: no value, repeated names in their order, and what is encoded.
		{cdn, "/", query(""), "/?"},
		{cdn, "/", query("a"), "/?a"},
		{cdn, "/", query("a="), "/?a="},
		{cdn, "/", query("a=1&b=2&a=3&a"), "/?a=1&b=2&a=3&a"},
		{cdn, "/", query("to=https%3A%2F%2Fexample.org%2F%3Fx%3D1%26y&n=a+b%20c&p=100%25"), "/?to=https%3A%2F%2Fexample.org%2F%3Fx%3D1%26y&n=a+b%20c&p=100%25"},
		{cdn, "/", query("a=b=c&&d?e"), "/?a=b=c&&d?e"},
		{cdn, "/a%2Fb%20c%0d%0aX-Evil:1", nil, "/a%2Fb%20c%0d%0aX-Evil:1"},
		{cdn, "/100%", query("%"), "/100%?%"},
		// Each of these would be another host if the name did not end with a /.
		{cdn, "//evil.example.org/", nil, "//evil.example.org/"},
		{cdn, `/\evil.example.org/`, nil, `/\evil.example.org/`},
		{cdn, "@evil.example.org/", nil, "/@evil.example.org/"},
		{cdn, ".evil.example.org/", nil, "/.evil.example.org/"},
		{cdn, ":80/", nil, "/:80/"},
		{cdn, "https://evil.example.org/", nil, "/https://evil.example.org/"},
		{cdn, "", nil, "/"},
		{cdn, "", query("@evil.example.org"), "/?@evil.example.org"},
		// None of these can come from a browser. They may not end the header.
		{cdn, "/a\r\nset-cookie: x=1", nil, "/a%0D%0Aset-cookie:%20x=1"},
		{cdn, "/", query("a\nb\tc\x00d"), "/?a%0Ab%09c%00d"},
		{cdn, "/caf\u00e9\u2028", query("\u00f6=\u20ac"), "/caf%C3%A9%E2%80%A8?%C3%B6=%E2%82%AC"},
		// Hosts that are not the name, whatever they look like.
		{"app.example.com.evil.example.org", "/a", nil, "/a"},
		{"www.app.example.com", "/a", nil, "/a"},
		{"example.com", "/a", nil, "/a"},
		{"app.example.com:8443", "/a", nil, "/a"},
		{"", "/a", nil, "/a"},
	}
	in, _ := json.Marshal(rows)
	script := "const startPage = true;\nconst ownName = '" + name + "';\n" + code + `
const rows = ` + string(in) + `;
console.log(JSON.stringify(rows.map(r => {
  const out = handler({request: {method: 'GET', uri: r.URI, querystring: {}, headers: r.Host ? {host: {value: r.Host}} : {},
    rawQueryString: () => r.Query === null ? undefined : r.Query}});
  return {keys: Object.keys(out).join(), headers: Object.keys(out.headers).join(), status: out.statusCode, to: out.headers.location.value,
    host: new URL(out.headers.location.value).host};
})));`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	var got []struct {
		Keys, Headers, To, Host string
		Status                  int
	}
	if err != nil || json.Unmarshal(out, &got) != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for i, r := range rows {
		g := got[i]
		if g.Status != 302 || g.Keys != "statusCode,statusDescription,headers" || g.Headers != "location" || g.To != "https://"+name+r.To {
			t.Errorf("%s with %q gets %+v, want %s", r.Host, r.URI, g, r.To)
		}
		if g.Host != name || strings.ContainsFunc(g.To, func(c rune) bool { return c <= ' ' || c > '~' }) {
			t.Errorf("%s with %q leads to the host %s, by %q", r.Host, r.URI, g.Host, g.To)
		}
	}
}
