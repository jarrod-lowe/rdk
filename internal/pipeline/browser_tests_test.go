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
