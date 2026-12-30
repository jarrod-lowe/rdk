package cdn

import (
	"encoding/json"
	"io/fs"
	"os/exec"
	"strings"
	"testing"
)

// The code that answers for a path runs in CloudFront. This runs it in node, with the line that
// the module puts before it. No path may come to the bucket as an empty key, as S3 then lists the
// files, which the CDN is allowed to do.
func TestPaths(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node is not installed, and what a visitor gets must not pass without a test of it")
	}
	code, err := fs.ReadFile(New().ModuleFS(), "paths.js")
	if err != nil {
		t.Fatal(err)
	}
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
	for i, startPage := range []string{"true", "false"} {
		in, _ := json.Marshal(rows)
		script := "const startPage = " + startPage + ";\n" + string(code) + `
const rows = ` + string(in) + `;
console.log(JSON.stringify(rows.map(r => {
  const event = {request: {method: 'GET', uri: r[0], querystring: {'list-type': {value: '2'}}, headers: {}}};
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
				t.Errorf("with startPage %s, %q is %q, want %q", startPage, r[0], got[j], r[1+i])
			}
			if strings.Trim(got[j], "/") == "" {
				t.Errorf("%q comes to S3 with no name of a file", r[0])
			}
		}
	}
}
