package pipeline

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/browsertests"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// browser-tests.sh with the real image, browser and npm registry, against sites on this computer.

const goodPage = `<!doctype html><title>x</title><link rel="stylesheet" href="/a.css"><body><script type="module" src="/a.js"></script>`

// site is what the server for the browser answers, by host and path. Each host is a site.
// Tests that run side by side read it, so none may change it.
var site = map[string]string{
	"good.test/":      goodPage,
	"good.test/a.js":  `const answer = await fetch("https://api.test:PORT/v1"); document.body.append(await answer.text());`,
	"good.test/a.css": "body { color: green }",
	"api.test/v1":     "hello from the API",
	"blank.test/":     `<!doctype html><title>x</title><body><div id="app"></div>`,
	"throws.test/":    `<!doctype html><title>x</title><body>hello<script>throw new Error("it broke")</script>`,
	"missing.test/":   `<!doctype html><title>x</title><body>hello<script src="/gone.js"></script>`,
	"calls.test/":     `<!doctype html><title>x</title><body>hello<script>fetch("https://other.test:PORT/").catch(() => {})</script>`,
	"other.test/":     "nobody may see this",
	"flaky.test/":     "hello",
	"skipped.test/":   "hello",
	"types.test/":     "hello",
}

// browserRepo is a repository with a definition of browser tests for each of these, whose site is
// https://<name>.test on this computer. All have the app web, which may use https://api.test.
//
// The container cannot find these names, and does not trust the certificate. The production code has
// no way in for tests, so a docker in front of the real one adds both.
func browserRepo(t *testing.T, names ...string) (s *sandbox, outputs string) {
	t.Helper()
	return browserRepoWith(t, nil, names...)
}

// browserRepoWith is browserRepo whose definitions can log in, in that way, if there is one.
func browserRepoWith(t *testing.T, pool *realLogin, names ...string) (s *sandbox, outputs string) {
	t.Helper()
	needBox(t)
	needTools(t, "pnpm")
	docker, err := exec.LookPath("docker")
	if err != nil {
		missing(t, "docker", err.Error())
	}
	curl, err := exec.LookPath("curl")
	if err != nil {
		missing(t, "curl", err.Error())
	}

	hosts := []string{"api.test", "other.test", "wrong.test"}
	if pool != nil {
		hosts = append(hosts, realLoginHost, realCognitoHost)
	}
	for _, name := range names {
		hosts = append(hosts, name+".test")
	}
	certificate, spki := certificateFor(t, hosts)
	var port string
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if pool != nil && pool.answer(w, r, host) {
			return
		}
		body, ok := site[host+r.URL.Path]
		if !ok {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		switch filepath.Ext(r.URL.Path) {
		case ".js":
			w.Header().Set("Content-Type", "text/javascript")
		case ".css":
			w.Header().Set("Content-Type", "text/css")
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = w.Write([]byte(strings.ReplaceAll(body, "PORT", port)))
	}))
	server.Listener.Close()
	if server.Listener, err = net.Listen("tcp", "0.0.0.0:0"); err != nil { // the containers come from another address
		t.Fatal(err)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	t.Cleanup(server.Close)
	_, port, _ = net.SplitHostPort(server.Listener.Addr().String())

	spec := sample()
	spec.PublishedApps = []schema.PublishedApp{{Name: "web", Bucket: "files", KeepOldFilesDays: 30, Settings: &schema.AppSettings{
		Source: map[string]string{"default": "https://api.test/settings.json"}, AllowedAddresses: map[string][]string{"default": {"https://api.test:" + port + "/v1", "https://wrong.test:" + port, "https://" + realLoginHost}, "prod": {"https://api.example.com"}}}}}
	values := map[string]any{}
	for _, name := range names {
		spec.BrowserTests = append(spec.BrowserTests, schema.BrowserTests{Name: name, App: "web", Login: pool != nil})
		vars := map[string]string{"RDK_SITE_URL": "https://" + name + ".test:" + port}
		if pool != nil {
			vars["RDK_LOGIN"] = pool.how(name)
		}
		values[name] = map[string]any{"role_arn": "arn:aws:iam::" + account + ":role/x", "values": vars}
	}
	raw, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	s = newSandbox(t, spec)
	links := []emit.Connected{{Target: "site", Kind: "cdn"}}
	if pool != nil {
		links = append(links, emit.Connected{Target: "people", Kind: "user-pool", Settings: map[string]any{"test_login": "tester"}})
	}
	for _, name := range names {
		if err := browsertests.New().Generate(map[string]any{"name": name}, emit.Context{Connected: links}, intoRepo{s}); err != nil {
			t.Fatal(err)
		}
	}
	added := ""
	for _, h := range hosts {
		added += " --add-host " + h + ":host-gateway"
	}
	ca := s.write("ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Certificate[0]})))
	for name, body := range map[string]string{
		"docker": `#!/usr/bin/env bash
if [ "$1" = run ]; then
  shift
  for a in "$@"; do
    case $a in
      RDK_ALLOWED=*) exec ` + docker + ` run` + added + ` "$@" ;;
      type=bind,src=*,dst=/w,readonly*)
        config=${a#type=bind,src=}
        config=${config%%,*}/rdk-managed/browser-tests/playwright.config.mjs
        sed 's|args: .*|args: ["--ignore-certificate-errors-spki-list=` + spki + `" + (RDK_LOGIN_HASH ? "," + RDK_LOGIN_HASH : "")],|' "$config" >"$config.new" && cat "$config.new" >"$config"
        ;;
    esac
  done
  set -- run "$@"
fi
exec ` + docker + ` "$@"
`,
		"curl": `#!/usr/bin/env bash
case "$*" in
  *.test:*) exec ` + curl + ` --noproxy '*' --cacert '` + ca + `' --connect-to '::127.0.0.1:` + port + `' "$@" ;;
  *) exec ` + curl + ` "$@" ;;
esac
`,
	} {
		if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if pool != nil {
		pool.inFrontOfGo(t, s, server.Listener.Addr().(*net.TCPAddr).Port, ca)
	}
	s.set("RUNNER_TEMP=")
	return s, s.write("outputs.json", string(raw))
}

// certificateFor is a certificate for these names, signed by itself, and what Chromium calls its key.
func certificateFor(t *testing.T, names []string) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "rdk"}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true}
	raw, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(public)
	return tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: key}, base64.StdEncoding.EncodeToString(sum[:])
}

// said is what a run wrote for each definition.
func said(out string) map[string]string {
	parts := map[string]string{}
	for _, part := range strings.Split(out, "== ")[1:] {
		name, text, _ := strings.Cut(part, ",")
		parts[name] = text
	}
	return parts
}

// The test that rdk writes, against a page that is right, and one for each thing that it looks for.
func TestRealBrowserFirstTest(t *testing.T) {
	t.Parallel()
	s, outputs := browserRepo(t, "good", "blank", "throws", "missing", "calls")
	code, out := s.run("browser-tests.sh", "dev", "--outputs", outputs, "--screenshots")
	if code != 1 || !strings.Contains(out, "error: these tests of dev failed: blank, throws, missing, calls\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	of := said(out)
	mustContain(t, "good", of["good"], "passed   opens.spec.ts: the page opens", "the tests good passed in dev: opens.spec.ts: the page opens\n")
	mustNotContain(t, "good", of["good"], "refused:")
	for name, want := range map[string]string{
		"blank":   "toHaveText",
		"throws":  "an exception: it broke",
		"missing": "/gone.js answered 404",
		"calls":   "refused: other.test:",
	} {
		mustContain(t, name, of[name], want, "FAILED   opens.spec.ts: the page opens", "when it was tried again", "error: the tests "+name+" found something wrong in dev: opens.spec.ts: the page opens. The log above says what\n")
		mustNotContain(t, name, of[name], "/tmp/", "test-results", s.repo+"/browser-tests")
	}
	mustContain(t, "calls", of["calls"], "is not an address that these tests may reach")
	pictures, _ := filepath.Glob(filepath.Join(s.repo, ".rdk/browser-tests/blank/*/*.png"))
	if len(pictures) != 2 {
		t.Errorf("%d screenshots of the blank page, want 2: %v\n%s", len(pictures), pictures, out)
	}
	if _, err := os.Stat(filepath.Join(s.repo, ".rdk/browser-tests/good")); err == nil {
		t.Error("there are screenshots of a page that is right")
	}
}

// What tests of the user's can and cannot do, and what the script says of how they end.
func TestRealBrowserTestsOfTheUser(t *testing.T) {
	t.Parallel()
	s, outputs := browserRepo(t, "good", "flaky", "skipped", "types")
	const imports = `import { expect, test } from "../../rdk-managed/browser-tests/rdk.ts";` + "\n"
	s.write("browser-tests/good/.env", "planted")
	s.write("browser-tests/good/help/page.ts", "export const path: string = \"/\";\n")
	s.write("browser-tests/good/closed.spec.ts", imports+`import { existsSync, readdirSync, writeFileSync } from "node:fs";
import net from "node:net";
import { path } from "./help/page.ts";
declare const process: { env: Record<string, string>; getuid: () => number };
test("knows where it is", async ({ environment, page }) => {
  expect(environment).toEqual({ name: "dev", type: "dev" });
  await page.goto(path);
  await expect(page.getByText("hello from the API")).toBeVisible();
});
test("has no way out", async ({ page, request }) => {
  const direct = await new Promise((done) => {
    net.connect(443, "1.1.1.1").on("connect", () => done("connected")).on("error", (e) => done("refused")).setTimeout(3000, () => done("refused"));
  });
  expect(direct).toBe("refused");
  const answer = await request.get("https://other.test:`+portOf(t, outputs)+`/");
  expect(await answer.text()).toBe("The relay of rdk's browser tests does not pass this address.\n");
  await page.goto("/");
  const worker = await page.evaluate((url) => new Promise((done) => {
    const socket = new WebSocket(url);
    socket.onopen = () => done("connected");
    socket.onerror = () => done("refused");
  }), "wss://other.test:`+portOf(t, outputs)+`/");
  expect(worker).toBe("refused");
});
test("sees nothing of the computer", () => {
  expect(process.getuid()).not.toBe(0);
  expect(Object.keys(process.env).filter((name) => /TOKEN|AWS|SECRET|GITHUB/.test(name))).toEqual([]);
  expect(existsSync("/w/browser-tests/good/.env")).toBe(false);
  expect(readdirSync("/w").sort()).toEqual(["browser-tests", "rdk-managed"]);
  expect(readdirSync("/w/browser-tests")).toEqual(["good"]);
  expect(() => writeFileSync("/w/x", "x")).toThrow();
});
test("prints", () => {
  console.log("::error::planted\x1b[31m");
});
`)
	s.write("browser-tests/flaky/opens.spec.ts", imports+`test("the second time", () => { expect(test.info().retry).toBe(1); });`+"\n")
	s.write("browser-tests/skipped/opens.spec.ts", imports+`test.skip("later", () => {});`+"\n")
	s.write("browser-tests/types/opens.spec.ts", "this is not TypeScript\n")
	s.set("GITHUB_ACTIONS=true", "AWS_SECRET_ACCESS_KEY=planted", "GITHUB_TOKEN=planted")
	code, out := s.run("browser-tests.sh", "dev", "--outputs", outputs)
	if code != 1 || !strings.Contains(out, "these tests of dev failed: skipped, types\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	of := said(out)
	mustContain(t, "good", of["good"], "the tests good passed in dev: ", "refused: other.test:", "::stop-commands::")
	mustNotContain(t, "good", of["good"], "\x1b")
	mustContain(t, "flaky", of["flaky"], "::warning::these tests of flaky failed in dev, and passed when they were tried again: opens.spec.ts: the second time.", "the tests flaky passed in dev")
	mustContain(t, "skipped", of["skipped"], "every test in browser-tests/skipped was skipped, so nothing was tested in dev: opens.spec.ts: later")
	mustContain(t, "types", of["types"], "::error::the tests types ")
}

func portOf(t *testing.T, outputs string) string {
	t.Helper()
	raw, err := os.ReadFile(outputs)
	if err != nil {
		t.Fatal(err)
	}
	var port int
	_, rest, _ := strings.Cut(string(raw), ".test:")
	if _, err := fmt.Sscanf(rest, "%d", &port); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(port)
}

// The code checks and typescript.sh format, in a project with no TypeScript app.
func TestRealChecksOfBrowserTests(t *testing.T) {
	t.Parallel()
	needTools(t, "osv-scanner", "oxfmt", "oxlint", "pnpm", "tsgolint", "typescript")
	s := realRepo(t, nil)
	if err := browsertests.New().Generate(map[string]any{"name": "pages"}, emit.Context{Connected: []emit.Connected{{Target: "site", Kind: "cdn"},
		{Target: "people", Kind: "user-pool", Settings: map[string]any{"test_login": "tester"}}}}, intoRepo{s}); err != nil {
		t.Fatal(err)
	}
	s.write("rdk-managed/pipeline/checks.json", `{"checks": ["ts-lint", "ts-vuln"], "browser_tests": ["pages"]}`)
	s.set("OSV_SCANNER_LOCAL_DB_CACHE_DIRECTORY=" + vulnerabilities(t, map[string][2]string{"GHSA-2222-2222-2222": {"playwright-core", ""}}))
	s.commit(nil)
	s.wants("ts-lint", true, "the format, the rules and the types are right: browser-tests/pages")
	s.wants("ts-vuln", true, "warning: playwright-core@", "GHSA-2222-2222-2222")
	const imports = `import { expect, test } from "../../rdk-managed/browser-tests/rdk.ts";` + "\n\n"
	const file = "browser-tests/pages/more.spec.ts"
	for says, code := range map[string]string{
		"the types are not right":     `test("x", async ({ page }) => {` + "\n" + `  await page.goto(1);` + "\n});\n",
		"no-floating-promises":        `test("x", ({ page }) => {` + "\n" + `  page.goto("/");` + "\n});\n",
		"has to say why":              `test("x", ({ page }) => {` + "\n  // oxlint-disable-next-line typescript/no-floating-promises\n" + `  page.goto("/");` + "\n});\n",
		"format browser-tests/pages ": `test("x", () => { expect(1).toBe(1) })` + "\n",
	} {
		s.write(file, strings.Replace(imports, "expect, test", map[bool]string{true: "expect, test", false: "test"}[strings.Contains(code, "expect(")], 1)+code)
		s.wants("ts-lint", false, says, "is not right: browser-tests/pages")
	}
	s.write(file, imports+`test("x", () => { expect(1).toBe(1) })`+"\n")
	if out := s.ts("format"); !strings.Contains(out, "changed "+file+"\n") || strings.Count(out, "changed ") != 1 {
		t.Errorf("format:\n%s", out)
	}
	if out := s.ts("format", "browser-tests/pages"); !strings.Contains(out, "the format of browser-tests/pages is right") {
		t.Errorf("format again:\n%s", out)
	}
	s.wants("ts-lint", true)
	if code, out := s.run("typescript.sh", "build", "browser-tests/pages"); code != 1 || !strings.Contains(out, "there is no typescript definition") {
		t.Errorf("build: exit %d:\n%s", code, out)
	}
}
