package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/browsertests"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/testfile"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

// The logic of browser-tests.sh, with a fake docker and curl, and nothing downloaded.
// real_browser_test.go has the browser, the packages and the box.

// fakeBrowserRepo is a repository with these definitions of browser tests, for the app web. The box
// answers for each what fake/<name>.json has, and exits with what fake/<name>.status has.
func fakeBrowserRepo(t *testing.T, definitions ...string) *sandbox {
	t.Helper()
	spec := sample()
	for _, d := range definitions {
		spec.BrowserTests = append(spec.BrowserTests, schema.BrowserTests{Name: d, App: "web"})
	}
	spec.PublishedApps = []schema.PublishedApp{{Name: "web", Bucket: "files", Settings: &schema.AppSettings{Source: map[string]string{"default": "https://a.example.com/s.json"},
		AllowedAddresses: map[string][]string{"default": {"https://api.dev.example.com/v1", "wss://live.dev.example.com:8443"}, "prod": {"https://api.example.com/v1"}}}},
		{Name: "other", Bucket: "more", Settings: &schema.AppSettings{AllowedAddresses: map[string][]string{"default": {"https://not-this-one.example.com"}}}}}
	s := newSandbox(t, spec)
	for _, d := range definitions {
		if err := browsertests.New().Generate(map[string]any{"name": d}, emit.Context{}, intoRepo{s}); err != nil {
			t.Fatal(err)
		}
		s.ended(d, 0, `{"passed": ["opens.spec.ts: the page opens"], "failed": [], "skipped": [], "again": []}`)
	}
	for name, body := range map[string]string{
		"docker": `#!/bin/sh
echo "docker $1" >>"$CALLS"
case $1 in
image) [ "$3" != --format ] || echo amd64 ;;
logs) echo ready; cat "$FAKE/log" 2>/dev/null ;;
run)
  printf 'arg %s\n' "$@" >>"$CALLS"
  for a; do case $a in RDK_TESTS=*) tests=${a#RDK_TESTS=} ;; type=bind,src=*,dst=/out*) out=${a#type=bind,src=}; out=${out%%,*} ;; type=bind,src=*,dst=/w,*) in=${a#type=bind,src=}; in=${in%%,*} ;; esac; done
  [ -n "$tests" ] || exit 0
  find "$in" -type f | sed "s|^$in/|has |" >>"$CALLS"
  echo "::error::planted"
  [ ! -f "$FAKE/$tests.json" ] || cat "$FAKE/$tests.json" >"$out/results.json"
  [ ! -f "$FAKE/$tests.link" ] || ln -s "$FAKE/$tests.link" "$out/results.json"
  [ ! -d "$FAKE/$tests.screenshots" ] || cp -R "$FAKE/$tests.screenshots" "$out/screenshots"
  exit "$(cat "$FAKE/$tests.status")" ;;
esac
`,
		"curl": `#!/bin/sh
echo "curl $*" >>"$CALLS"
echo x >>"$CALLS.tries"
if [ "$(wc -l <"$CALLS.tries")" -le "${FAKE_SILENT:-0}" ]; then echo "curl: (6) Could not resolve host" >&2; exit 6; fi
printf %s "${FAKE_CODE:-200}"
`,
		"sleep": "#!/bin/sh\necho \"sleep $*\" >>\"$CALLS\"\n",
	} {
		if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// In the place of pnpm, and of two minutes.
	const lib = "rdk-managed/pipeline/packages-lib.sh"
	s.write(lib, s.file(filepath.Join(s.repo, lib))+"install_packages() { mkdir -- \"$1/node_modules\"; }\n")
	s.set("FAKE="+filepath.Join(s.repo, "fake"), "RUNNER_TEMP=", "HOME="+s.tmp)
	return s
}

func (s *sandbox) ended(definition string, status int, results string) {
	s.write("fake/"+definition+".json", results)
	s.write("fake/"+definition+".status", string(rune('0'+status)))
}

// sites is what terraform says of these definitions.
func sites(definitions ...string) string {
	out := map[string]any{}
	for _, d := range definitions {
		out[d] = map[string]any{"values": map[string]string{"RDK_SITE_URL": "https://" + d + ".cloudfront.net"}}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func (s *sandbox) browser(environment, outputs string, more ...string) (int, string) {
	s.t.Helper()
	return s.run("browser-tests.sh", append([]string{environment, "--outputs", s.write("outputs.json", outputs)}, more...)...)
}

// What each container is, and is given.
func TestTheBoxesOfBrowserTestsAreClosed(t *testing.T) {
	t.Parallel()
	s := fakeBrowserRepo(t, "pages")
	s.write("browser-tests/pages/.env", "planted")
	s.write("browser-tests/pages/node_modules/x/index.js", "planted")
	s.set("HTTPS_PROXY=http://user:"+"password@proxy", "GITHUB_TOKEN=planted", "AWS_SECRET_ACCESS_KEY=planted")
	code, out := s.browser("dev", sites("pages"))
	if code != 0 || !strings.Contains(out, "the tests pages passed in dev: opens.spec.ts: the page opens\n") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	runs := strings.Split(s.log(), "docker run\n")
	if len(runs) != 3 {
		t.Fatalf("%d containers, want 2:\n%s", len(runs)-1, s.log())
	}
	relay, browser := runs[1], runs[2]
	for what, log := range map[string]string{"relay": relay, "browser": browser} {
		mustContain(t, what, log, "arg --cap-drop\narg ALL\n", "arg --security-opt\narg no-new-privileges\n", "arg --read-only\n", "arg --rm\n", "arg --pull\narg never\n", "arg --pids-limit\n",
			"arg --memory\n", "arg --memory-swap\n", "arg --env\narg HTTPS_PROXY=\n", "arg --entrypoint\narg node\n")
		mustNotContain(t, what, log, "password", "planted", "arg -v", "--volume", "--publish", "--privileged", "docker.sock", "arg --user\narg 0:", "has browser-tests/pages/.env", "has browser-tests/pages/node_modules")
		if !regexp.MustCompile(`arg mcr\.microsoft\.com/playwright@sha256:[0-9a-f]{64}\n`).MatchString(log) {
			t.Errorf("%s: it has another image, or one without its hash:\n%s", what, log)
		}
	}
	mustContain(t, "relay", relay, "arg RDK_ALLOWED=api.dev.example.com:443,live.dev.example.com:8443,pages.cloudfront.net:443\n", "arg relay.mjs\n")
	mustNotContain(t, "relay", relay, "arg --network\narg none", "RDK_SITE_URL", "/out")
	mustContain(t, "browser", browser, "arg --network\narg none\n", "arg RDK_SITE_URL=https://pages.cloudfront.net\n", "arg RDK_ENVIRONMENT=dev\n", "arg RDK_ENVIRONMENT_TYPE=dev\n", "arg RDK_SCREENSHOTS=no\n",
		"dst=/w,readonly", ",dst=/run/rdk,readonly\n", "arg rdk-managed/browser-tests/inside.mjs\n", "arg --pass-with-no-tests\n", "has browser-tests/pages/opens.spec.ts\n")
	mustNotContain(t, "browser", browser, "--forbid-only", "has rdk-managed/browser-tests/relay.mjs")
	after := browser[strings.Index(browser, "has "):]
	if !strings.Contains(after, "docker rm\n") || !strings.Contains(after, "docker volume\n") || !strings.Contains(after, "docker network\n") {
		t.Errorf("not all of it is removed:\n%s", after)
	}
	if left, _ := filepath.Glob(filepath.Join(s.tmp, ".cache/rdk/typescript/work.*")); len(left) != 0 {
		t.Errorf("%v is left", left)
	}

	// Production has its own addresses.
	if code, out := s.browser("prod", sites("pages")); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	mustContain(t, "production", s.log(), "arg RDK_ALLOWED=api.example.com:443,pages.cloudfront.net:443\n")

	// A site whose bucket has no app, and an app with no settings, reach only the site.
	for _, app := range []string{"", `, "app": "gone"`} {
		s := fakeBrowserRepo(t, "pages")
		p := "rdk-managed/pipeline/environments.json"
		s.write(p, regexp.MustCompile(`,\s*"app": "web"`).ReplaceAllString(s.file(filepath.Join(s.repo, p)), app))
		if code, out := s.browser("dev", sites("pages")); code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		mustContain(t, "no app", s.log(), "arg RDK_ALLOWED=pages.cloudfront.net:443\n")
	}
}

func TestHowBrowserTestsEnd(t *testing.T) {
	t.Parallel()
	results := func(passed, failed, skipped, again string) string {
		return `{"passed": [` + passed + `], "failed": [` + failed + `], "skipped": [` + skipped + `], "again": [` + again + `]}`
	}
	for name, tt := range map[string]struct {
		environment string
		status      int
		results     string // "" for none
		code        int
		says        string
	}{
		"passed":              {"dev", 0, results(`"a", "b"`, "", `"c"`, ""), 0, "the tests pages passed in dev: a, b. Skipped: c\n"},
		"failed":              {"dev", 1, results(`"a"`, `"b", "c"`, "", ""), 1, "::error::the tests pages found something wrong in dev: b, c. The log above says what\n"},
		"tried again":         {"dev", 0, results(`"a"`, "", "", `"b"`), 0, "::warning::these tests of pages failed in dev, and passed when they were tried again: b."},
		"only the second try": {"dev", 0, results("", "", "", `"b"`), 0, "the tests pages passed in dev: b\n"},
		"all skipped":         {"stage", 0, results("", "", `"a"`, ""), 1, "every test in browser-tests/pages was skipped, so nothing was tested in stage: a"},
		"skipped in prod":     {"prod", 0, results("", "", `"a"`, ""), 0, "no test of pages ran in prod, which is allowed in production. Skipped: a\n"},
		"no tests":            {"dev", 0, results("", "", "", ""), 1, "there are no tests in browser-tests/pages, so nothing was tested in dev"},
		"no tests in prod":    {"prod", 0, results("", "", "", ""), 0, "no test of pages ran in prod, which is allowed in production\n"},
		"stopped":             {"prod", 1, results(`"a"`, "", `"b"`, ""), 1, "the tests pages did not run to their end in prod"},
		"nothing left":        {"dev", 0, "", 1, "did not run to their end"},
		"not results":         {"dev", 0, `{"passed": []}`, 1, "did not run to their end"},
		"two results":         {"dev", 0, results(`"a"`, "", "", "") + results(`"a"`, "", "", ""), 1, "did not run to their end"},
		"an odd name":         {"dev", 0, results(`"a\n::error::x\u001b[31m##[group]"`, "", "", ""), 0, "passed in dev: a?::error::x?[31m# #[group]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := fakeBrowserRepo(t, "pages")
			s.ended("pages", tt.status, tt.results)
			if tt.results == "" {
				_ = os.Remove(filepath.Join(s.repo, "fake/pages.json"))
			}
			s.set("GITHUB_ACTIONS=true")
			code, out := s.browser(tt.environment, sites("pages"))
			if code != tt.code || !strings.Contains(out, tt.says) {
				t.Errorf("exit %d, want %d and %q:\n%s", code, tt.code, tt.says, out)
			}
			mustContain(t, "calls", s.log(), "arg --forbid-only\n")
			// What the box says is between two words that it cannot know.
			if !regexp.MustCompile(`::stop-commands::(rdk-[0-9a-f]{32})\n::error::planted\n\n::rdk-[0-9a-f]{32}::\n`).MatchString(out) {
				t.Errorf("the output of the box can give commands:\n%s", out)
			}
		})
	}
	// The results are the container's, so a link in their place could show a file of this computer.
	s := fakeBrowserRepo(t, "pages")
	_ = os.Remove(filepath.Join(s.repo, "fake/pages.json"))
	s.write("fake/pages.link", results(`"a file of this computer"`, "", "", ""))
	if code, out := s.browser("dev", sites("pages")); code != 1 || strings.Contains(out, "a file of this computer") {
		t.Errorf("a link: exit %d:\n%s", code, out)
	}
}

func TestEachDefinitionOfBrowserTestsRuns(t *testing.T) {
	t.Parallel()
	s := fakeBrowserRepo(t, "admin", "gone", "pages")
	s.ended("admin", 1, `{"passed": [], "failed": ["x"], "skipped": [], "again": []}`)
	if err := os.RemoveAll(filepath.Join(s.repo, "browser-tests/gone")); err != nil {
		t.Fatal(err)
	}
	s.write("fake/log", "refused other.example.com:443\nrefused evil.example.com:80\nfailed api.dev.example.com:443 ETIMEDOUT\n")
	code, out := s.browser("dev", sites("admin", "gone", "pages"))
	if code != 1 {
		t.Errorf("exit %d", code)
	}
	mustContain(t, "output", out, "there is no directory browser-tests/gone: run rdk apply", "the tests pages passed in dev", "error: these tests of dev failed: admin, gone\n",
		"refused: other.example.com:443, which is neither the site nor in settings_allowed_addresses of its app\n", "refused: evil.example.com:80,", "could not be reached: api.dev.example.com:443 ETIMEDOUT\n")
	if strings.Contains(s.log(), "has browser-tests/admin/opens.spec.ts") != true || strings.Count(s.log(), "has browser-tests/") != 2 {
		t.Errorf("a box has the tests of another definition:\n%s", s.log())
	}
}

func TestBrowserTestsWaitForTheSite(t *testing.T) {
	t.Parallel()
	s := fakeBrowserRepo(t, "pages")
	s.set("FAKE_SILENT=2")
	code, out := s.browser("dev", sites("pages"))
	if code != 0 || strings.Count(s.log(), "sleep 5\n") != 2 || strings.Count(out, "waiting for https://pages.cloudfront.net to answer\n") != 1 {
		t.Errorf("exit %d:\n%s\n%s", code, out, s.log())
	}
	// Two minutes are over at once here.
	const script = "rdk-managed/pipeline/browser-tests.sh"
	for set, want := range map[string]string{"FAKE_SILENT=99": "Could not resolve host", "FAKE_CODE=503": "it answers 503"} {
		s := fakeBrowserRepo(t, "pages")
		s.exe(script, strings.Replace(s.file(filepath.Join(s.repo, script)), "-lt 120", "-lt 0", 1))
		s.set(set)
		if code, out := s.browser("dev", sites("pages")); code != 1 || !strings.Contains(out, "https://pages.cloudfront.net does not answer") || !strings.Contains(out, want) || strings.Contains(s.log(), "docker run") {
			t.Errorf("%s: exit %d:\n%s", set, code, out)
		}
	}
}

func TestScreenshotsStayOnTheComputer(t *testing.T) {
	t.Parallel()
	s := fakeBrowserRepo(t, "pages")
	s.write("fake/pages.screenshots/opens/test-failed-1.png", "a picture")
	s.write("fake/pages.screenshots/opens/error-context.md", "planted")
	s.write(".rdk/browser-tests/pages/old/test-failed-1.png", "of the last run")
	code, out := s.browser("dev", sites("pages"), "--screenshots")
	if code != 0 || !strings.Contains(out, "the screenshots are in .rdk/browser-tests/pages: 1 files") || !strings.Contains(s.log(), "arg RDK_SCREENSHOTS=yes\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if got, _ := filepath.Glob(filepath.Join(s.repo, ".rdk/browser-tests/pages/*/*")); len(got) != 1 || s.file(got[0]) != "a picture" {
		t.Errorf("it kept %v", got)
	}
	if got := s.file(filepath.Join(s.repo, ".rdk/.gitignore")); got != "*\n" {
		t.Errorf(".rdk/.gitignore has %q", got)
	}
	s.set("GITHUB_ACTIONS=true")
	if code, out := s.browser("dev", sites("pages"), "--screenshots"); code != 1 || !strings.Contains(out, "--screenshots is only for your own computer") {
		t.Errorf("in the pipeline: exit %d:\n%s", code, out)
	}
}

func TestWhatBrowserTestsRefuse(t *testing.T) {
	t.Parallel()
	site := func(url string) string { return `{"pages": {"values": {"RDK_SITE_URL": "` + url + `"}}}` }
	for name, outputs := range map[string]string{
		"nothing": "", "no definition": "{}", "a list": "[]", "no values": `{"pages": {}}`, "more values": `{"pages": {"values": {"RDK_SITE_URL": "https://a.example.com", "PATH": "/x"}}}`,
		"http": site("http://a.example.com"), "two hosts": site("https://a.example.com,evil.example.com"), "a password": site("https://a:b@example.com"), "a command": site("https://a.example.com/$(x)"),
	} {
		s := fakeBrowserRepo(t, "pages")
		if code, out := s.browser("dev", outputs); code != 1 || strings.Contains(s.log(), "docker run") || strings.Contains(s.log(), "curl") {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
	s := fakeBrowserRepo(t, "pages")
	for want, args := range map[string][]string{
		"usage: browser-tests.sh": {}, "there is no file nope": {"dev", "--outputs", "nope"}, "nowhere": {"nowhere"},
	} {
		if code, out := s.run("browser-tests.sh", args...); code != 1 || !strings.Contains(out, want) {
			t.Errorf("%v: exit %d, want %q:\n%s", args, code, want, out)
		}
	}
	if code, out := s.run("deploy-tests.sh", "dev", "--screenshots"); code != 1 || !strings.Contains(out, "usage: deploy-tests.sh") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(s.repo, "browser-tests/pages/x.ts")); err != nil {
		t.Fatal(err)
	}
	if code, out := s.browser("dev", sites("pages")); code != 1 || !strings.Contains(out, "browser-tests/pages/x.ts is neither a file nor a directory") {
		t.Errorf("a link: exit %d:\n%s", code, out)
	}
	s = newSandbox(t, sample())
	if code, out := s.run("browser-tests.sh", "dev"); code != 1 || !strings.Contains(out, "no definition of the kind browser-tests") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// The deployment saves what the tests need, and only that, and the workflow gets their names.
func TestApplySavesWhatBrowserTestsNeed(t *testing.T) {
	t.Parallel()
	s := fakeBrowserRepo(t, "pages")
	s.set("RUNNER_TEMP=" + s.tmp)
	if err := testfile.Write(filepath.Join(s.bin, "terraform"), []byte(strings.Replace(fakeTerraform, "case \"$1\" in\n", "case \"$1\" in\noutput) echo '{\"pages\": 1}' ;;\n", 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	s.replaceInEnvironments(`"published_apps"`, `"not_published"`)
	if code, out := s.run("apply.sh", "dev"); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	file := filepath.Join(s.tmp, "rdk-browser-tests", "outputs.json")
	mustContain(t, "calls", s.log(), "terraform output -no-color -json rdk_browser_tests\n")
	mustNotContain(t, "calls", s.log(), "rdk_deploy_tests")
	mustContain(t, "step outputs", s.outputs(), "browser_tests="+file+"\n")
	if got := s.file(file); got != "{\"pages\": 1}\n" {
		t.Errorf("saved %q", got)
	}
	if code, out := s.run("matrices.sh"); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	mustContain(t, "step outputs", s.outputs(), "browser_tests=[\"pages\"]\n", "deploy_tests=[]\n")
}

// The browser in the image is the one of its version of Playwright, and only that works with it.
func TestTheBrowsersImageIsForTheVersionOfPlaywright(t *testing.T) {
	t.Parallel()
	version, err := browsertests.Playwright()
	if err != nil {
		t.Fatal(err)
	}
	b, err := static.ReadFile("static/scripts/packages-lib.sh")
	if err != nil {
		t.Fatal(err)
	}
	if m := regexp.MustCompile(`(?m)^playwright_version=(.*)$`).FindSubmatch(b); m == nil || string(m[1]) != version {
		t.Errorf("the image is for %s, and rdk-managed/browser-tests/package.json has %s", m, version)
	}
}

// --- tests that log in ---

func init() { testkit.OwnModule() }

const (
	aSignature = "not-a-real-signature"
	aToken     = "header.payload." + aSignature
	loginHost  = "acme-dev-people.auth.ap-southeast-2.amazoncognito.com"
)

// loginRepo is fakeBrowserRepo with a test login for each definition. The program that gets a token is
// a fake one, which has to be built first.
func loginRepo(t *testing.T, definitions ...string) *sandbox {
	t.Helper()
	s := fakeBrowserRepo(t, definitions...)
	const p = "rdk-managed/pipeline/environments.json"
	s.write(p, strings.NewReplacer(`"app": "web"`, `"app": "web", "login": true`,
		// An app has to have the login's host among its addresses, for browsers.
		`"https://api.dev.example.com/v1"`, `"https://api.dev.example.com/v1", "https://`+loginHost+`", "https://`+loginHost+`:8443"`).Replace(s.file(filepath.Join(s.repo, p))))
	s.write("rdk-managed/browser-login/go.mod", "module x\n")
	s.write("fake/token", aToken+"\n")
	docker := filepath.Join(s.bin, "docker")
	for name, body := range map[string]string{
		"docker": strings.Replace(s.file(docker), "echo \"docker $1\" >>\"$CALLS\"\n",
			"echo \"docker $1\" >>\"$CALLS\"\n"+`env | grep -E '^(AWS_[APRS]|ACTIONS_ID_TOKEN_|RDK_LOGIN)[A-Z_]*=.' | sed 's/^/docker has /' >>"$CALLS"
[ "$1" != run ] || cat "$FAKE/said" 2>/dev/null
`, 1),
		"go": `#!/bin/sh
echo "go $* GOWORK=$GOWORK GOFLAGS=$GOFLAGS" >>"$CALLS"
env | grep -E '^(AWS_[APRS]|ACTIONS_ID_TOKEN_)[A-Z_]*=.' | sed 's/^/go has /' >>"$CALLS"
[ -z "$FAKE_NO_BUILD" ] || { echo "does not compile" >&2; exit 1; }
while [ "$1" != -o ]; do shift; done
cat >"$2" <<'X'
#!/bin/sh
echo "login with $RDK_LOGIN" >>"$CALLS"
env | grep -E '^(AWS_[APRS]|ACTIONS_ID_TOKEN_)[A-Z_]*=.' | sort | sed 's/^/login has /' >>"$CALLS"
echo "another run is logging in" >&2
[ ! -f "$FAKE/refused" ] || { cat "$FAKE/refused" >&2; exit 1; }
cat "$FAKE/token"
X
chmod +x "$2"
`,
		"aws": `#!/bin/sh
echo "aws $*" >>"$CALLS"
[ -z "$FAKE_REFUSED" ] || { echo "An error occurred (AccessDenied)" >&2; exit 254; }
echo '{"Credentials": {"AccessKeyId": "ASIAFAKE", "SecretAccessKey": "fake-secret", "SessionToken": "fake-session"}}'
`,
		"curl": strings.Replace(s.file(filepath.Join(s.bin, "curl")), "echo \"curl $*\" >>\"$CALLS\"\n", `echo "curl $*" >>"$CALLS"
env | grep -E '^(AWS_[APRS]|ACTIONS_ID_TOKEN_)[A-Z_]*=.' | sed 's/^/curl has /' >>"$CALLS"
case "$*" in *audience=*) cat >/dev/null; echo '{"value": "the.jobs.token"}'; exit ;; esac
`, 1),
	} {
		if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.set("AWS_PROFILE=", "AWS_ACCESS_KEY_ID=", "AWS_SECRET_ACCESS_KEY=", "AWS_SESSION_TOKEN=")
	return s
}

// logins is what terraform says of these definitions, with how each logs in.
func logins(how string, definitions ...string) string {
	out := map[string]any{}
	for _, d := range definitions {
		out[d] = map[string]any{"role_arn": "arn:aws:iam::" + account + ":role/rdk/acme/dev/acme-dev-" + d,
			"values": map[string]string{"RDK_SITE_URL": "https://" + d + ".cloudfront.net", "RDK_LOGIN": how}}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

const howToLogIn = `{"client_id":"app","login_url":"https://` + loginHost + `","pool_id":"ap-southeast-2_Fake"}`

// Only the program that gets the token has credentials, and only the box has the token. No list of
// processes and no output shows it.
func TestBrowserTestsLogInOutsideTheBox(t *testing.T) {
	t.Parallel()
	s := loginRepo(t, "admin", "pages")
	s.write("fake/said", "the page has "+aToken+" and "+aToken+"\nand cut: hea..."+aSignature+"\n")
	s.write("fake/log", "refused "+aSignature+".example.com:443\n")
	s.ended("pages", 0, `{"passed": ["opens.spec.ts: `+aToken+`"], "failed": [], "skipped": ["x: `+strings.Repeat("a", 180)+aSignature+`"], "again": []}`)
	code, out := s.run("browser-tests.sh", append([]string{"dev"}, s.inPipeline(logins(howToLogIn, "admin", "pages"))...)...)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	log := s.log()
	mustContain(t, "output", out, "::add-mask::"+aToken+"\n", "::add-mask::fake-secret\n", "::add-mask::fake-session\n", "another run is logging in\n",
		"the page has (the login token) and (the login token)\nand cut: hea...(the login token)\n", "the tests pages passed in dev: opens.spec.ts: (the login token). Skipped: x: aaa", "refused: (the login token).example.com:443")
	if rest := strings.ReplaceAll(out, "::add-mask::"+aToken+"\n", ""); strings.Contains(rest, aSignature) || strings.Contains(rest, aSignature[:12]) {
		t.Errorf("the output has the token:\n%s", out)
	}
	if strings.Index(out, "::add-mask::") > strings.Index(out, "the page has") {
		t.Error("the token is masked too late")
	}
	mustNotContain(t, "calls", log, "arg "+aToken, "go has", "curl has", "docker has AWS_", "docker has ACTIONS_", "login has ACTIONS_", "arg AWS_", "arg RDK_LOGIN_TOKEN=")
	mustContain(t, "calls", log, "arg --env\narg RDK_LOGIN_TOKEN\n", "docker has RDK_LOGIN_TOKEN="+aToken+"\n", "arg RDK_LOGIN_URL=https://"+loginHost+"\n",
		"login with "+howToLogIn+"\nlogin has AWS_ACCESS_KEY_ID=ASIAFAKE\nlogin has AWS_REGION=ap-southeast-2\nlogin has AWS_SECRET_ACCESS_KEY=fake-secret\nlogin has AWS_SESSION_TOKEN=fake-session\n",
		"--role-arn arn:aws:iam::"+account+":role/rdk/acme/dev/acme-dev-pages --role-session-name rdk-browser-tests", "GOWORK=off GOFLAGS=-mod=readonly\n",
		// The relay does not pass the host of the login, whatever the app may use.
		"arg RDK_ALLOWED=api.dev.example.com:443,live.dev.example.com:8443,pages.cloudfront.net:443\n")
	if strings.Count(log, "go build") != 1 || strings.Count(log, "login with") != 2 || strings.Count(log, "assume-role") != 2 {
		t.Errorf("it builds the program more than once, or logs in not once for each definition:\n%s", log)
	}
	// Every container gets it that has to, and no other command of docker's.
	if n := strings.Count(log, "docker has RDK_LOGIN_TOKEN="); n != 2 {
		t.Errorf("%d commands of docker have the token, want 2:\n%s", n, log)
	}
	// It lasts 15 minutes, so all that takes long comes before it.
	last := log[strings.LastIndex(log, "login with"):]
	if strings.Contains(last, "curl ") || strings.Count(last, "docker run\n") != 1 || !strings.Contains(last, "arg RDK_TESTS=pages\n") {
		t.Errorf("the tests do not come right after the login:\n%s", last)
	}
	if left, _ := filepath.Glob(filepath.Join(s.tmp, ".cache/rdk/typescript/work.*")); len(left) != 0 {
		t.Errorf("%v is left", left)
	}
}

// On a laptop the person's own login is all there is, and nothing takes a role.
func TestBrowserTestsLogInOnALaptop(t *testing.T) {
	t.Parallel()
	s := loginRepo(t, "pages")
	s.set("AWS_PROFILE=mine")
	code, out := s.browser("dev", logins(howToLogIn, "pages"))
	if code != 0 || strings.Contains(out, aSignature) || strings.Contains(out, "::add-mask::") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "calls", s.log(), "login has AWS_PROFILE=mine\n", "arg --env\narg RDK_LOGIN_TOKEN\n")
	mustNotContain(t, "calls", s.log(), "assume-role")
}

func TestBrowserTestsWithLoginsOff(t *testing.T) {
	t.Parallel()
	s := loginRepo(t, "pages")
	code, out := s.run("browser-tests.sh", append([]string{"dev"}, s.inPipeline(logins("off", "pages"))...)...)
	if code != 0 {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "calls", s.log(), "arg RDK_LOGIN_URL=off\n")
	mustNotContain(t, "calls", s.log(), "RDK_LOGIN_TOKEN", "go build", "assume-role", "audience=", "login with")
}

func TestWhenBrowserTestsCannotLogIn(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		set, file, content, outputs string
		says                        []string
	}{
		"the pool refuses":     {file: "fake/refused", content: "logging in as the test login: AWS answers 400 X\n", says: []string{"AWS answers 400 X\n", "::error::the tests pages could not log in to dev, so nothing was tested: the log above says why\n"}},
		"no token":             {file: "fake/token", content: "", says: []string{"could not log in"}},
		"something else":       {file: "fake/token", content: "planted $(x)\n", says: []string{"could not log in"}},
		"no role":              {set: "FAKE_REFUSED=yes", says: []string{"::error::AWS does not let this job use the role of the tests pages in dev", "could not log in"}},
		"no permission":        {set: "ACTIONS_ID_TOKEN_REQUEST_URL=", says: []string{"it needs the permission id-token: write", "could not log in"}},
		"it does not build":    {set: "FAKE_NO_BUILD=yes", says: []string{"does not compile", "::error::the program that gets a token for the tests, rdk-managed/browser-login, could not be built"}},
		"the site is the pool": {outputs: strings.ReplaceAll(logins(howToLogIn, "pages"), "pages.cloudfront.net", loginHost), says: []string{"cannot read which addresses"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := loginRepo(t, "pages")
			outputs := tt.outputs
			if outputs == "" {
				outputs = logins(howToLogIn, "pages")
			}
			args := append([]string{"dev"}, s.inPipeline(outputs)...)
			if tt.set != "" {
				s.set(tt.set)
			}
			if tt.file != "" {
				s.write(tt.file, tt.content)
			}
			code, out := s.run("browser-tests.sh", args...)
			if code != 1 {
				t.Errorf("exit %d", code)
			}
			mustContain(t, "output", out, tt.says...)
			mustNotContain(t, "output", out, "planted", aSignature)
			mustNotContain(t, "calls", s.log(), "arg RDK_TESTS=")
		})
	}
}

// What Terraform says has to fit the definitions, and nothing in it is a secret.
func TestWhatBrowserTestsRefuseOfALogin(t *testing.T) {
	t.Parallel()
	good := logins(howToLogIn, "pages")
	for name, outputs := range map[string]string{
		"no login":            sites("pages"),
		"no role":             strings.Replace(good, `"role_arn"`, `"role"`, 1),
		"another account":     strings.Replace(good, account, "222222222222", 1),
		"a secret":            logins(strings.Replace(howToLogIn, "{", `{"secret":"x",`, 1), "pages"),
		"http":                logins(strings.Replace(howToLogIn, "https", "http", 1), "pages"),
		"not an address":      logins(strings.Replace(howToLogIn, loginHost, "a.example.com,b", 1), "pages"),
		"a word":              logins("on", "pages"),
		"nothing":             logins("", "pages"),
		"a login nobody uses": "", // the definition has none, and Terraform gives one
	} {
		s := loginRepo(t, "pages")
		if outputs == "" {
			s, outputs = fakeBrowserRepo(t, "pages"), good
		}
		if code, out := s.browser("dev", outputs); code != 1 || !strings.Contains(out, "or how to log in, for pages") || strings.Contains(s.log(), "docker run") {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
}
