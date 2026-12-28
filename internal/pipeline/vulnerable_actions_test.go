package pipeline

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// fakeGitHub is a GitHub for zizmor, with git's own server for the repositories in it, and
// an advisory for bad/action before 1.2.4. It returns the commits of the tags, and what
// was asked of the advisories.
func fakeGitHub(t *testing.T, s *sandbox) (commits map[string]string, asked func() []string) {
	t.Helper()
	root := t.TempDir()
	commits = map[string]string{}
	for repo, tags := range map[string][]string{"bad/action": {"v1.2.3", "v1.2.4"}, "good/action": {"v1.0.0", "v1.0.1"}} {
		dir := filepath.Join(root, repo+".git")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "init", "-q")
		for _, tag := range tags {
			gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", tag)
			gitIn(t, dir, "tag", tag)
			gitIn(t, dir, "tag", "-f", tag[:2]) // the tag that moves, such as v1
			out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
			if err != nil {
				t.Fatal(err)
			}
			commits[repo+" "+tag] = strings.TrimSpace(string(out))
		}
	}
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	git := &cgi.Handler{Path: filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"), Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}, InheritEnv: []string{"PATH"}}
	queries := make(chan string, 100)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// git's way of giving a token, and the API's.
		if _, password, _ := r.BasicAuth(); password != "a-token" && r.Header.Get("Authorization") != "Bearer a-token" {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/api/v3/advisories" {
			// zizmor leaves this out. GitHub does not mind, and git's own server does.
			r.Header.Set("Content-Type", "application/x-git-upload-pack-request")
			git.ServeHTTP(w, r)
			return
		}
		affects := r.URL.Query().Get("affects")
		queries <- affects
		advisories := []map[string]any{}
		if affects == "bad/action@v1.2.3" {
			advisories = append(advisories, map[string]any{"ghsa_id": "GHSA-aaaa-bbbb-cccc", "severity": "low", "vulnerabilities": []any{
				map[string]any{"package": map[string]string{"ecosystem": "actions", "name": "bad/action"}, "first_patched_version": "1.2.4"},
			}})
		}
		_ = json.NewEncoder(w).Encode(advisories)
	}))
	authority, certificate := localCertificate(t)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	t.Cleanup(server.Close)
	ca := filepath.Join(s.tmp, "ca.pem")
	if err := testfile.Write(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: authority}), 0o644); err != nil {
		t.Fatal(err)
	}
	s.set("GH_HOST="+strings.TrimPrefix(server.URL, "https://"), "GH_TOKEN=a-token", "GITHUB_TOKEN=", "SSL_CERT_FILE="+ca,
		"HTTPS_PROXY=", "https_proxy=", "ALL_PROXY=", "all_proxy=", "XDG_CACHE_HOME="+os.Getenv("XDG_CACHE_HOME"))
	return commits, func() []string {
		var out []string
		for len(queries) > 0 {
			out = append(out, <-queries)
		}
		return out
	}
}

// localCertificate is one for 127.0.0.1, and the authority that signed it. The one that
// httptest has is its own authority, which zizmor does not accept.
func localCertificate(t *testing.T) (authority []byte, certificate tls.Certificate) {
	t.Helper()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "a test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if authority, err = x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey); err != nil {
		t.Fatal(err)
	}
	signed, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return authority, tls.Certificate{Certificate: [][]byte{signed}, PrivateKey: key}
}

// zizmor itself, with a GitHub that is not real: an action that is pinned by a hash is
// looked up by the version whose tag is at the hash, whatever the comment says.
func TestRealVulnerableActions(t *testing.T) {
	t.Parallel()
	needTools(t, "zizmor")
	if runtime.GOOS != "linux" {
		t.Skip("NOT TESTED: zizmor takes the fake GitHub's certificate from SSL_CERT_FILE only on Linux")
	}
	s := realRepo(t, nil)
	commits, asked := fakeGitHub(t, s)
	const head = "name: mine\non: push\npermissions: {}\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n"
	check := func(name, uses string, args []string, pass bool, says, affects string) {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(s.repo, "x")); err != nil {
			t.Fatal(err)
		}
		s.write("x/.github/workflows/w.yml", head+"      - uses: "+uses+"\n")
		code, out := s.run("vulnerable-actions.sh", append(args, filepath.Join(s.repo, "x"))...)
		if (code == 0) != pass || !strings.Contains(out, says) {
			t.Errorf("%s: exit %d, want it to pass: %v, and to say %q:\n%s", name, code, pass, says, out)
		}
		if got := strings.Join(asked(), " "); got != affects {
			t.Errorf("%s: asked about %q, want %q", name, got, affects)
		}
	}
	bad, better, good := commits["bad/action v1.2.3"], commits["bad/action v1.2.4"], commits["good/action v1.0.0"]
	check("a known vulnerability, of a low severity", "bad/action@"+bad+" # v1.2.3", nil, false,
		"x/.github/workflows/w.yml:8: uses: bad/action@"+bad+": https://github.com/advisories/GHSA-aaaa-bbbb-cccc", "bad/action@v1.2.3")
	check("in a part of the action", "bad/action/sub@"+bad+" # v1.2.3", nil, false, "GHSA-aaaa-bbbb-cccc", "bad/action@v1.2.3")
	check("the comment is wrong", "bad/action@"+bad+" # v1.2.4", nil, false, "GHSA-aaaa-bbbb-cccc", "bad/action@v1.2.3")
	check("corrected", "bad/action@"+better+" # v1.2.4", []string{"--versions"}, true, "no action here has a known vulnerability", "bad/action@v1.2.4")
	check("another action", "good/action@"+good+" # v1.0.0", []string{"--versions"}, true, "no action here", "good/action@v1.0.0")
	check("the wrong version", "good/action@"+good+" # v1.0.1", []string{"--versions"}, false, "w.yml:8: v1.0.1: action's hash pin has mismatched", "good/action@v1.0.0")
	check("the wrong version, and nobody asked", "good/action@"+good+" # v1.0.1", nil, true, "no action here", "good/action@v1.0.0")
	// What zizmor cannot do, as the script and the documents say.
	check("a hash with no tag", "bad/action@"+strings.Repeat("ab", 20)+" # v1.2.3", nil, true, "no action here", "")
	check("a hash with no tag, by its comment", "bad/action@"+strings.Repeat("ab", 20)+" # v1.2.3", []string{"--versions"}, false, "w.yml:8: v1.2.3: action's hash pin has mismatched", "")
	check("a job that never runs", "good/action@"+good+"\n  b:\n    if: false\n    runs-on: ubuntu-latest\n    steps:\n      - uses: bad/action@"+bad, nil, true, "no action here", "good/action@v1.0.0")
	check("accepted", "bad/action@"+bad+" # zizmor: ignore[known-vulnerable-actions] a test", nil, true, "no action here", "bad/action@v1.2.3")

	// In every place that the generated workflow, and rdk's own, look at.
	// The real actions there are not in this GitHub.
	for _, dir := range []string{".github", "rdk-managed/pipeline/actions"} {
		if code, out := s.run("vulnerable-actions.sh", filepath.Join(s.repo, dir)); code == 0 || !strings.Contains(out, "can't access actions/") {
			t.Errorf("%s: exit %d:\n%s", dir, code, out)
		}
		if err := os.RemoveAll(filepath.Join(s.repo, dir)); err != nil {
			t.Fatal(err)
		}
	}
	const action = "name: a\ndescription: a\nruns:\n  using: composite\n  steps:\n"
	for file, dir := range map[string]string{
		"rdk-managed/pipeline/actions/x/action.yml": "rdk-managed/pipeline/actions",
		".github/workflows/w.yml":                   ".github",
		".github/actions/x/action.yml":              ".github",
		"static/workflow.yml":                       "static/workflow.yml",
	} {
		start := head
		if strings.HasSuffix(file, "action.yml") {
			start = action
		}
		path := s.write(file, start+"      - uses: bad/action@"+bad+" # v1.2.3\n")
		if code, out := s.run("vulnerable-actions.sh", filepath.Join(s.repo, dir)); code == 0 || !strings.Contains(out, "GHSA-aaaa-bbbb-cccc") {
			t.Errorf("%s: exit %d:\n%s", file, code, out)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	_ = asked()

	s.set("GH_TOKEN=another")
	check("GitHub refuses", "good/action@"+good+" # v1.0.0", nil, false, "nothing is known about the actions", "")
	s.set("GH_TOKEN=")
	check("no token", "good/action@"+good+" # v1.0.0", nil, false, "GH_TOKEN is not set", "")
}

// The annotation is what GitHub shows without the log, so it names the actions, in one line
// that is not too long to read.
func TestTheErrorNamesTheVulnerableActions(t *testing.T) {
	t.Parallel()
	type place = map[string]any
	at := func(file, kind, feature, annotation string) place {
		return place{
			"symbolic": place{"kind": kind, "annotation": annotation, "key": place{"Local": place{"verbatim_path": file}}},
			"concrete": place{"feature": feature, "location": place{"start_point": place{"row": 7}}},
		}
	}
	vulnerable := func(file, uses string) place {
		return place{"ident": "known-vulnerable-actions", "ignored": false, "desc": "x", "locations": []place{at(file, "Primary", "uses: "+uses, "GHSA-aaaa-bbbb-cccc")}}
	}
	mismatch := func(file, uses string) place {
		return place{"ident": "ref-version-mismatch", "ignored": false, "desc": "the comment is wrong", "locations": []place{
			at(file, "Hidden", "name: a@b\n        uses: "+uses, "this step"), at(file, "Related", uses, "is pointed to by"), at(file, "Primary", "v1.0.1", "tag points to"),
		}}
	}
	var many []place
	for _, action := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		for _, file := range []string{"1.yml", "2.yml", "3.yml", "4.yml", "5.yml"} {
			many = append(many, vulnerable(file, "o/"+action+"@v1"))
		}
	}
	const raise, correct = "raise the version", "Correct the hash or the comment"
	for name, tt := range map[string]struct {
		found       []place
		args        []string
		says, never []string
	}{
		"one": {[]place{vulnerable("w.yml", "bad/action@v1")}, nil,
			[]string{"these actions have known vulnerabilities: bad/action (w.yml). ", raise}, []string{"comment"}},
		"in quotes, in a part of the action, twice in a file": {
			[]place{vulnerable("w.yml", `"bad/action/sub@v1"`), vulnerable("w.yml", `'bad/action/sub@v2'`), vulnerable("x.yml", "bad/action/sub@v1")}, nil,
			[]string{": bad/action/sub (w.yml, x.yml). "}, nil},
		"versions, and nobody asked": {[]place{vulnerable("w.yml", "bad/action@v1"), mismatch("w.yml", "good/action@v1")}, nil,
			[]string{"bad/action (w.yml)"}, []string{"good/action", "comment"}},
		"only versions": {[]place{mismatch("w.yml", "good/action@v1")}, []string{"--versions"},
			[]string{"these actions do not have the version that the comment says: good/action (w.yml). ", correct}, []string{"vulnerabilities", raise}},
		"both": {[]place{vulnerable("w.yml", "bad/action@v1"), mismatch("w.yml", "good/action@v1")}, []string{"--versions"},
			[]string{"vulnerabilities: bad/action (w.yml). ", raise, "the comment says: good/action (w.yml). ", correct}, nil},
		"many": {many, nil,
			[]string{"o/a (1.yml, 2.yml, 3.yml, 2 more files), o/b (", "o/e (1.yml, 2.yml, 3.yml, 2 more files), 2 more actions. "}, []string{"o/f", "4.yml"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, sample())
			answer, err := json.Marshal(tt.found)
			if err != nil {
				t.Fatal(err)
			}
			s.write("answer.json", string(answer))
			if err := testfile.Write(filepath.Join(s.repo, "rdk-managed/pipeline/install-tool.sh"), []byte("#!/bin/sh\necho \"$FAKE_ZIZMOR\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			fake := filepath.Join(s.bin, "zizmor")
			if err := testfile.Write(fake, []byte("#!/bin/sh\ncat \"$ANSWER\"\nexit 14\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			s.set("GITHUB_ACTIONS=true", "GH_TOKEN=x", "FAKE_ZIZMOR="+fake, "ANSWER="+filepath.Join(s.repo, "answer.json"))
			code, out := s.run("vulnerable-actions.sh", append(tt.args, "x")...)
			_, annotation, _ := strings.Cut(out, "::error::")
			if code == 0 || strings.Count(out, "::error::") != 1 || strings.Count(annotation, "\n") != 1 || len(annotation) > 800 {
				t.Errorf("exit %d, and not one short annotation:\n%s", code, out)
			}
			mustContain(t, "annotation", annotation, tt.says...)
			for _, never := range tt.never {
				if strings.Contains(annotation, never) {
					t.Errorf("%q is in the annotation:\n%s", never, annotation)
				}
			}
		})
	}
}
