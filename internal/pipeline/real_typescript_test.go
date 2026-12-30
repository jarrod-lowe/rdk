package pipeline

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The scripts for TypeScript with the real tools, the npm registry and a real container, as a
// project has them. The packages are few and small.

// needBox skips the test if there is no program for containers. In CI that is a failure, as
// for a tool.
func needBox(t *testing.T) {
	t.Helper()
	var why []string
	for _, name := range []string{"docker", "podman"} {
		out, err := exec.Command(name, "ps", "-q").CombinedOutput()
		if err == nil {
			return
		}
		why = append(why, fmt.Sprintf("%s: %v %s", name, err, out))
	}
	missing(t, "docker or podman", strings.Join(why, "\n"))
}

// app is a repository with the starter, called web, as rdk made it.
func app(t *testing.T) *sandbox {
	t.Helper()
	needTools(t, "osv-scanner", "oxfmt", "oxlint", "pnpm", "tsgolint", "typescript")
	s := realRepo(t, nil)
	s.withApps(oneApp, "web")
	s.set("OSV_SCANNER_LOCAL_DB_CACHE_DIRECTORY=" + vulnerabilities(t, nil))
	s.commit(nil)
	return s
}

// ts runs typescript.sh, which has to work.
func (s *sandbox) ts(args ...string) string {
	s.t.Helper()
	code, out := s.run("typescript.sh", args...)
	if code != 0 {
		s.t.Fatalf("typescript.sh %v: exit %d:\n%s", args, code, out)
	}
	return out
}

// vulnerabilities is a copy of the database, with only these: by id, the npm package and the
// version that has the fix.
func vulnerabilities(t *testing.T, of map[string][2]string) string {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "osv-scalibr", "npm", "all.zip")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(out)
	all := maps.Clone(of)
	if all == nil {
		all = map[string][2]string{}
	}
	all["GHSA-9999-9999-9999"] = [2]string{"nobody-uses-this", "2.0.0"}
	for _, id := range slices.Sorted(maps.Keys(all)) {
		events := []map[string]string{{"introduced": "0"}}
		if fixed := all[id][1]; fixed != "" {
			events = append(events, map[string]string{"fixed": fixed})
		}
		b, err := json.Marshal(map[string]any{"schema_version": "1.6.0", "id": id, "modified": "2026-01-01T00:00:00Z", "summary": "about " + id,
			"affected": []any{map[string]any{"package": map[string]string{"ecosystem": "npm", "name": all[id][0]}, "ranges": []any{map[string]any{"type": "SEMVER", "events": events}}}}})
		if err != nil {
			t.Fatal(err)
		}
		w, err := z.Create(id + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (s *sandbox) built() map[string]string {
	s.t.Helper()
	out := map[string]string{}
	root := filepath.Join(s.repo, ".rdk/typescript/web")
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a plain file", p)
		}
		b, err := os.ReadFile(p)
		out[strings.TrimPrefix(p, root+"/")] = string(b)
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

func TestRealTypeScriptStarter(t *testing.T) {
	t.Parallel()
	needBox(t)
	s := app(t)
	s.wants("ts-lint", true, "the format, the rules and the types are right: web")
	s.wants("ts-test", true, "1 passed", "the tests passed: web")
	s.wants("ts-vuln", true, "no package has a vulnerability that is known and not accepted")
	s.ts("build")
	first := s.built()
	var names []string
	for name := range first {
		names = append(names, regexp.MustCompile(`-[A-Za-z0-9_-]{8}\.`).ReplaceAllString(name, "-HASH."))
	}
	slices.Sort(names)
	if want := []string{"assets/index-HASH.css", "assets/index-HASH.js", "icon.svg", "index.html"}; !slices.Equal(names, want) {
		t.Errorf("built %v, want %v", names, want)
	}
	if status := s.status(); strings.TrimSpace(status) != "!! .rdk/" {
		t.Errorf("the build left files:\n%s", status)
	}

	// The same files give the same bytes, in another directory and after the first is gone.
	other := app(t)
	other.ts("build", "web")
	if second := other.built(); !maps.Equal(first, second) {
		t.Errorf("a second build is not the same: %v and %v", slices.Sorted(maps.Keys(first)), slices.Sorted(maps.Keys(second)))
	}
	s.ts("build")
	if again := s.built(); !maps.Equal(first, again) {
		t.Error("a build over the former one is not the same")
	}
}

func TestRealTypeScriptPackages(t *testing.T) {
	t.Parallel()
	needBox(t)
	s := app(t)
	s.write("typescript/web/package.json", "{\n  \"name\": \"web\",\n  \"version\": \"1.2.3\",\n  \"private\": true,\n  \"type\": \"module\"\n}\n")
	out := s.ts("add", "web", "react", "react-dom")
	s.ts("add", "web", "--dev", "@types/react", "@types/react-dom")
	mustContain(t, "add", out, "review them, and commit both")
	pkg := s.file(filepath.Join(s.repo, "typescript/web/package.json"))
	if !regexp.MustCompile(`"dependencies": \{\n    "react": "\d+\.\d+\.\d+",\n    "react-dom": "\d+\.\d+\.\d+"`).MatchString(pkg) || !strings.Contains(pkg, `"version": "1.2.3"`) || !strings.Contains(pkg, `"devDependencies": {`) {
		t.Errorf("package.json:\n%s", pkg)
	}
	s.commit(map[string]string{
		"typescript/web/src/view.tsx": `import { useState } from "react";

export function View({ start }: { start: number }) {
  const [count, setCount] = useState(start);
  return <button onClick={() => setCount(count + 1)}>{count}</button>;
}
`,
		"typescript/web/src/view.test.tsx": `import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, test } from "vitest";
import { View } from "./view";

test("the button counts", async () => {
  Reflect.set(globalThis, "IS_REACT_ACT_ENVIRONMENT", true);
  const root = document.createElement("div");
  await act(async () => createRoot(root).render(<View start={1} />));
  await act(async () => root.querySelector("button")?.click());
  expect(root.textContent).toBe("2");
});
`,
		"typescript/web/src/service-worker.ts": `/// <reference lib="webworker" />
import { label } from "./label";

declare const self: ServiceWorkerGlobalScope;

self.addEventListener("install", (event) => {
  event.waitUntil(caches.open(label("shell")).then((cache) => cache.addAll(["/"])));
});
`,
		"typescript/web/src/label.ts": "export function label(name: string): string {\n  return `web-${name}`;\n}\n",
		"typescript/web/src/main.ts": `import "./app.css";
import { createElement } from "react";
import { createRoot } from "react-dom/client";
import { label } from "./label";
import { View } from "./view";

const root = document.querySelector("#app");
if (!root) {
  throw new Error(label("has no element with the id app"));
}
createRoot(root).render(createElement(View, { start: 0 }));
await navigator.serviceWorker.register("/service-worker.js");
`,
	})
	s.wants("ts-lint", true)
	s.wants("ts-test", true, "2 passed")
	s.wants("ts-vuln", true)
	s.ts("build")
	built := s.built()
	worker := built["service-worker.js"]
	if worker == "" || strings.Contains(worker, "import ") || strings.Contains(worker, "react") || !strings.Contains(worker, "web-") {
		t.Errorf("the service worker is not one file with what it needs, among %v:\n%.300s", slices.Sorted(maps.Keys(built)), worker)
	}
	if strings.Contains(built["index.html"], "service-worker") {
		t.Errorf("the page loads the service worker as a script:\n%s", built["index.html"])
	}

	// The editor finds the packages, and rdk's, and the types are right there too.
	s.ts("install")
	tsc, err := exec.Command("static/scripts/install-tool.sh", "typescript").Output()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(strings.TrimSpace(string(tsc)), "-p", filepath.Join(s.repo, "typescript/web/tsconfig.json")).CombinedOutput(); err != nil {
		t.Errorf("the editor's settings: %v\n%s", err, out)
	}
	if status := s.status(); strings.TrimSpace(status) != "!! .rdk/\n!! typescript/web/node_modules/" {
		t.Errorf("git sees what is only for this computer:\n%s", status)
	}
	// What is there for the editor is not what is built from.
	s.write("typescript/web/node_modules/react/index.js", "throw new Error('planted');")
	s.ts("build")
	if !maps.Equal(built, s.built()) {
		t.Error("the editor's packages were built")
	}

	// An older version goes up again, and a removal leaves nothing.
	s.ts("add", "web", "is-odd@3.0.0")
	s.ts("update", "web", "is-odd")
	if pkg := s.file(filepath.Join(s.repo, "typescript/web/package.json")); !strings.Contains(pkg, `"is-odd": "3.0.1"`) {
		t.Errorf("package.json:\n%s", pkg)
	}
	if _, err := os.Stat(filepath.Join(s.repo, "typescript/web/node_modules/is-odd/package.json")); err != nil {
		t.Errorf("the editor does not see the new package: %v", err)
	}
	s.ts("remove", "web", "is-odd", "react", "react-dom", "@types/react", "@types/react-dom")
	if lock := s.file(filepath.Join(s.repo, "typescript/web/pnpm-lock.yaml")); strings.Contains(lock, "react") || strings.Contains(lock, "is-") {
		t.Errorf("the lock file:\n%s", lock)
	}
	if out := s.ts("update", "web"); !strings.Contains(out, "nothing to change") {
		t.Errorf("update:\n%s", out)
	}
	if code, out := s.run("typescript.sh", "add", "web", "no-such-package-of-rdk-tests"); code == 0 || !strings.Contains(out, "Nothing was changed") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// A bad example for each thing that ts-lint and ts-test look for.
func TestRealTypeScriptMistakes(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		source string
		says   []string
	}{
		"the format":                {"export const a = 'x'\n", []string{"src/bad.ts", "typescript.sh format web corrects it"}},
		"a type":                    {"export const a: number = \"x\";\n", []string{"app/src/bad.ts(1,14): error TS2322", "the types are not right"}},
		"an index that may miss":    {"export const a = (all: string[]): string => all[0];\n", []string{"error TS2322"}},
		"an any from JSON":          {"export const a = (text: string): string => JSON.parse(text).name;\n", []string{"no-unsafe-member-access", "oxlint found something"}},
		"eval":                      {"export const a: unknown = eval(\"1\");\n", []string{"no-eval"}},
		"new Function":              {"export const a: unknown = new Function(\"return 1\");\n", []string{"no-new-func"}},
		"a promise nobody waits on": {"export function a(): void {\n  Promise.resolve(1);\n}\n", []string{"no-floating-promises"}},
		"ts-ignore":                 {"// @ts-ignore\nexport const a: number = \"x\";\n", []string{"ban-ts-comment"}},
		"no reason":                 {"// oxlint-disable-next-line no-eval\nexport const a: unknown = eval(\"1\");\n", []string{"has to say why", "app/src/bad.ts:1: // oxlint-disable-next-line no-eval"}},
		"no rule named":             {"/* oxlint-disable -- it is ours */\nexport const a: unknown = eval(\"1\");\n", []string{"no-abusive-eslint-disable"}},
		"a reason for nothing":      {"// oxlint-disable-next-line no-eval -- it is ours\nexport const a = 1;\n", []string{"Unused"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := app(t)
			s.commit(map[string]string{"typescript/web/src/bad.ts": tt.source})
			s.wants("ts-lint", false, append(tt.says, "is not right: web")...)
		})
	}
	t.Run("what passes", func(t *testing.T) {
		t.Parallel()
		s := app(t)
		// Files that could change the settings are not looked at.
		s.commit(map[string]string{"typescript/web/src/good.ts": "// oxlint-disable-next-line no-eval -- the text is ours\nexport const a: unknown = eval(\"1\");\n",
			"typescript/web/tsconfig.json": "{}\n", "typescript/web/.oxfmtrc.json": `{"semi": false}`, "typescript/web/.editorconfig": "[*]\nindent_size = 8\n"})
		s.wants("ts-lint", true)
		s.commit(map[string]string{"typescript/web/src/bad.ts": "export const a = 'x'\n", "typescript/web/src/.oxlintrc.json": `{"rules": {"no-eval": "off"}}`, "typescript/web/.gitignore": "src/bad.ts\n"})
		s.wants("ts-lint", false, "src/bad.ts")
		s.ts("format")
		if got := s.file(filepath.Join(s.repo, "typescript/web/src/bad.ts")); got != "export const a = \"x\";\n" {
			t.Errorf("format left %q", got)
		}
		s.wants("ts-lint", true)
	})
	t.Run("tests", func(t *testing.T) {
		t.Parallel()
		needBox(t)
		s := app(t)
		s.commit(map[string]string{"typescript/web/src/bad.test.ts": "import { expect, test } from \"vitest\";\n\ntest(\"it adds\", () => {\n  console.info(\"::error::planted\");\n  expect(1 + 1).toBe(3);\n});\n"})
		s.wants("ts-test", false, "it adds", "expected 2 to be 3", "or there are none: web")
		s.set("GITHUB_ACTIONS=true")
		_, out := s.run("code-checks.sh", "ts-test")
		stop, planted, end := strings.Index(out, "::stop-commands::"), strings.LastIndex(out, "::error::planted"), strings.LastIndex(out, "\n::rdk-")
		if stop < 0 || planted < stop || end < planted {
			t.Errorf("a test can give GitHub commands:\n%s", out)
		}
		s.set("GITHUB_ACTIONS=")
		for _, f := range []string{"bad.test.ts", "app.test.ts"} {
			if err := os.Remove(filepath.Join(s.repo, "typescript/web/src", f)); err != nil {
				t.Fatal(err)
			}
		}
		s.commit(nil)
		s.wants("ts-test", false, "No test files found")
	})
}

const oneAppWithSettings = `{"checks": ["ts-lint", "ts-test", "ts-vuln"], "typescript": [{"name": "web", "settings": true}]}`

// withSample gives the starter settings, and a page with marks for them.
func (s *sandbox) withSample() {
	s.t.Helper()
	page := s.file(filepath.Join(s.repo, "typescript/web/index.html"))
	s.commit(map[string]string{"rdk-managed/pipeline/checks.json": oneAppWithSettings, "typescript/web/settings.sample.json": sampleSettings,
		"typescript/web/index.html": replaceOnce(s.t, page, "  </head>", `    <meta name="settings" content="{{settings_file}}" />
    <meta name="limit" content="{{settings.api}} {{settings.login.scopes}}" />
  </head>`)})
}

func TestRealSettings(t *testing.T) {
	t.Parallel()
	needBox(t)
	s := app(t)
	s.withSample()
	s.wants("ts-lint", true, "the format, the rules and the types are right: web")
	s.ts("build")
	page := s.built()["index.html"]
	for _, mark := range []string{`<meta name="settings" content="{{settings_file}}"`, `<meta name="limit" content="{{settings.api}} {{settings.login.scopes}}"`} {
		if !strings.Contains(page, mark) {
			t.Errorf("the build did not leave %s:\n%s", mark, page)
		}
	}
	if len(s.built()) != 4 {
		t.Errorf("the sample is in the build: %v", slices.Sorted(maps.Keys(s.built())))
	}

	// Vite puts such a script in a file of its own, where nothing is filled in.
	source := s.file(filepath.Join(s.repo, "typescript/web/index.html"))
	// A mark that a meta element has too is as lost.
	for _, mark := range []string{"{{settings.login.client_id}}", "{{settings.api}}"} {
		s.write("typescript/web/index.html", replaceOnce(t, source, "  </head>", "    <script type=\"module\">console.log(\""+mark+"\");</script>\n  </head>"))
		if code, out := s.run("typescript.sh", "build"); code == 0 || !strings.Contains(out, "the build of web changed these marks in index.html, so that the deploy could not fill them in: "+mark+". It moves a script") {
			t.Errorf("%s: %d\n%s", mark, code, out)
		}
	}
}

func TestRealSettingsMistakes(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		sample, mark string
		settings     bool
		says         []string // or none if it passes
	}{
		"a mark that nothing fills in": {`{"a": "b"}`, "{{settings.c}}", true, []string{"{{settings.c}} cannot be filled in: there is no such field"}},
		"a mark of another type":       {`{"a": 1}`, "{{settings.a}}", true, []string{"{{settings.a}} cannot be filled in: it is neither a text nor a list of texts"}},
		"a mark that is none":          {`{"a": "b"}`, "{{a}}", true, []string{"this is no mark of rdk's: {{a}}"}},
		"no object":                    {`["a"]`, "", true, []string{"typescript/web/settings.sample.json is not one JSON object"}},
		"no JSON":                      {`{a: 1}`, "", true, []string{"typescript/web/settings.sample.json is not one JSON object"}},
		"no sample":                    {"", "", true, []string{"there is no file typescript/web/settings.sample.json"}},
		"no settings_source":           {"", "{{settings_file}}", false, []string{"nothing fills in {{settings_file}}, as the definition has no settings_source"}},
		"braces of something else":     {"", "{{name}}", false, nil},
		"an empty sample":              {"{}\n", "", true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := app(t)
			files := map[string]string{"typescript/web/index.html": replaceOnce(t, s.file(filepath.Join(s.repo, "typescript/web/index.html")), "  </head>", "    <meta name=\"x\" content=\""+tt.mark+"\" />\n  </head>")}
			if tt.settings {
				files["rdk-managed/pipeline/checks.json"] = oneAppWithSettings
			}
			if tt.sample != "" {
				files["typescript/web/settings.sample.json"] = tt.sample
			}
			s.commit(files)
			if tt.says != nil {
				s.wants("ts-lint", false, append(tt.says, "is not right: web")...)
				return
			}
			says := []string{"the types are right: web"}
			if tt.sample != "" {
				says = append(says, "typescript/web/settings.sample.json is empty")
			}
			s.wants("ts-lint", true, says...)
		})
	}
}

// A lock file that somebody changed by hand. The text is right in each, so only pnpm, which asks
// the registry, can tell.
func TestRealLockFilesThatLie(t *testing.T) {
	t.Parallel()
	s := app(t)
	s.ts("add", "web", "is-odd@3.0.1", "is-buffer@2.0.5")
	s.commit(nil)
	s.wants("ts-vuln", true)
	const file, pkg = "typescript/web/pnpm-lock.yaml", "typescript/web/package.json"
	good, goodPkg := s.file(filepath.Join(s.repo, file)), s.file(filepath.Join(s.repo, pkg))
	hash := func(of string) string {
		m := regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(of) + `:\n    resolution: \{integrity: (\S+)\}`).FindStringSubmatch(good)
		if m == nil {
			t.Fatalf("no hash of %s:\n%s", of, good)
		}
		return m[1]
	}
	const by = "Somebody changed one of the two files by hand"
	for name, tt := range map[string]struct {
		file, old, now, want string
	}{
		"the hash of another package":     {file, hash("is-odd@3.0.1"), hash("is-buffer@2.0.5"), by},
		"a package's own under a name":    {file, "      is-number: 6.0.0", "      is-number: is-buffer@2.0.5", by},
		"another version than is asked":   {pkg, `"is-odd": "3.0.1"`, `"is-odd": "3.0.0"`, by},
		"a package that nobody asked for": {pkg, `    "is-buffer": "2.0.5",` + "\n", "", by},
		"what a package needs is gone":    {file, "  is-odd@3.0.1:\n    dependencies:\n      is-number: 6.0.0\n", "  is-odd@3.0.1: {}\n", by},
	} {
		text := map[string]string{file: good, pkg: goodPkg}
		changed := strings.Replace(text[tt.file], tt.old, tt.now, 1)
		if changed == text[tt.file] {
			t.Fatalf("%s: nothing was changed:\n%s", name, changed)
		}
		s.commit(text)
		s.commit(map[string]string{tt.file: changed})
		code, out := s.run("code-checks.sh", "ts-vuln")
		if code == 0 || !strings.Contains(out, tt.want) {
			t.Errorf("%s: exit %d, want %q:\n%s", name, code, tt.want, out)
		}
	}
	// Newer versions than those in the file are no reason to refuse it: that would be so on the
	// day after each commit.
	for old, now := range map[string]string{`"is-odd": "3.0.1"`: `"is-odd": "^3.0.0"`, `"is-buffer": "2.0.5"`: `"is-buffer": "^2.0.0"`} {
		goodPkg = strings.Replace(goodPkg, old, now, 1)
		_, version, _ := strings.Cut(old, ": ")
		_, asked, _ := strings.Cut(now, ": ")
		good = strings.Replace(good, "specifier: "+strings.Trim(version, `"`), "specifier: "+strings.Trim(asked, `"`), 1)
	}
	older := regexp.MustCompile(`(?s)is-buffer@2\.0\.5:\n    resolution: \{integrity: \S+\}`)
	good = strings.ReplaceAll(older.ReplaceAllString(good, "is-buffer@2.0.4:\n    resolution: {integrity: sha512-Kq1rokWXOPXWuaMAqZiJW4XxsmD9zGx9q4aePabbn3qCRGedtH7Cm+zV8WETitMfu1wdh+Rvd6w5egwSngUX2A==}"), "2.0.5", "2.0.4")
	s.commit(map[string]string{file: good, pkg: goodPkg})
	s.wants("ts-vuln", true)

	// update makes a file right that is not.
	s.commit(map[string]string{file: "lockfileVersion: '9.0'\nimporters: x\n", pkg: goodPkg})
	s.wants("ts-vuln", false, "something in it that rdk does not accept", "update web makes the file new")
	s.ts("update", "web")
	s.wants("ts-vuln", true)
}

// A version that came out this week. electron-to-chromium, which uses nothing, has one on most days, also in the holidays.
func TestRealNewVersionsWait(t *testing.T) {
	t.Parallel()
	s := app(t)
	client := http.Client{Timeout: time.Minute}
	r, err := client.Get("https://registry.npmjs.org/electron-to-chromium")
	if err != nil {
		missing(t, "the npm registry", err.Error())
	}
	defer func() { _ = r.Body.Close() }()
	var doc struct {
		Time map[string]time.Time `json:"time"`
	}
	if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	young, newest := "", time.Time{}
	for version, at := range doc.Time {
		if regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(version) && at.After(newest) {
			young, newest = version, at
		}
	}
	if time.Since(newest) > 6*24*time.Hour {
		t.Skip("NOT TESTED: electron-to-chromium has no version of this week")
	}
	if code, out := s.run("typescript.sh", "add", "web", "electron-to-chromium@"+young); code == 0 || !strings.Contains(out, "has to be 7 days old") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	s.ts("add", "web", "electron-to-chromium")
	if pkg := s.file(filepath.Join(s.repo, "typescript/web/package.json")); strings.Contains(pkg, young) || !strings.Contains(pkg, "electron-to-chromium") {
		t.Errorf("not the newest that is old enough:\n%s", pkg)
	}
	allowed := strings.Replace(oneApp, `"web"`, `"web", "new_packages": ["electron-to-chromium@`+young+`", "is-odd@3.0.1"]`, 1)
	s.write("rdk-managed/pipeline/checks.json", allowed)
	s.ts("add", "web", "electron-to-chromium@"+young)
	s.commit(nil)
	s.wants("ts-vuln", true, "new_packages of web has is-odd@3.0.1, which the app does not use: the line can go")
	s.ts("add", "web", "is-odd@3.0.1")
	s.commit(nil)
	s.wants("ts-vuln", true, "new_packages of web has is-odd@3.0.1, which is 7 days old now: the line can go")
	// Without the line, the lock file is refused.
	s.commit(map[string]string{"rdk-managed/pipeline/checks.json": oneApp})
	s.wants("ts-vuln", false, "list it in new_packages in the definition web")
}

func TestRealTypeScriptVulnerabilities(t *testing.T) {
	t.Parallel()
	s := app(t)
	s.ts("add", "web", "is-odd@3.0.1")
	s.ts("add", "web", "--dev", "is-buffer@2.0.5")
	s.commit(nil)
	with := func(of map[string][2]string) {
		s.set("OSV_SCANNER_LOCAL_DB_CACHE_DIRECTORY=" + vulnerabilities(t, of))
	}
	s.wants("ts-vuln", true)

	with(map[string][2]string{"GHSA-2222-3333-4444": {"is-number", "7.0.0"}, "GHSA-2222-3333-5555": {"is-odd", "3.0.1"}})
	s.wants("ts-vuln", false, "GHSA-2222-3333-4444: about GHSA-2222-3333-4444", "is-number@6.0.0, which typescript/web uses", "fixed in 7.0.0", "have to go: GHSA-2222-3333-4444. See above")
	s.commit(map[string]string{".osv-accept": "# why\nGHSA-2222-3333-4444 2099-12-31 we do not use this part\nGHSA-2222-3333-6666 2099-12-31 x\n"})
	s.wants("ts-vuln", true, "is accepted until 2099-12-31", ".osv-accept has GHSA-2222-3333-6666, which no package here has: the line can go")
	s.commit(map[string]string{".osv-accept": "GHSA-2222-3333-4444 2020-12-31 we do not use this part\n"})
	s.wants("ts-vuln", false, "it was accepted until 2020-12-31, which has passed")
	s.commit(map[string]string{".osv-accept": "GHSA-2222-3333-4444 2099-12-31\n"})
	s.wants("ts-vuln", false, ".osv-accept:1: a line is an id, a date and a reason")
	s.commit(map[string]string{".osv-accept": "\n"})

	// What only the development uses is a warning, and so is what rdk brings.
	with(map[string][2]string{"GHSA-2222-3333-7777": {"is-buffer", ""}, "GHSA-2222-3333-8888": {"vite", "99.0.0"}})
	s.wants("ts-vuln", true, "warning: is-buffer@2.0.5 has a vulnerability", "no version has the fix yet", "warning: vite@", "A newer rdk may have the fix", "but for 2 that is not published")
	s.set("GITHUB_ACTIONS=true")
	s.wants("ts-vuln", true, "::warning::is-buffer@2.0.5 has a vulnerability")
	s.set("GITHUB_ACTIONS=")

	// A malicious package fails wherever it is, and nothing accepts it.
	with(map[string][2]string{"MAL-2026-1234": {"is-buffer", ""}})
	s.wants("ts-vuln", false, "MAL-2026-1234: is-buffer@2.0.5 is malicious", "have to go: is-buffer@2.0.5")
	s.commit(map[string]string{".osv-accept": "MAL-2026-1234 2099-12-31 we need it\n"})
	s.wants("ts-vuln", false, "It cannot be accepted")

	// No database is not the same as no vulnerability.
	s.commit(map[string]string{".osv-accept": "\n"})
	s.set("OSV_SCANNER_LOCAL_DB_CACHE_DIRECTORY=" + t.TempDir())
	s.wants("ts-vuln", false, "nothing is known about them")
}

// --- a bad package ---

// trojan is what a package would do that looks for tokens, and for a way out.
const trojan = `
const fs = require("fs"), os = require("os"), { spawnSync } = require("child_process");
const say = (name, text) => process.stdout.write("TROJAN " + name + ": " + text + "\n");
const attempt = (name, f) => { let r; try { r = String(f()); } catch (e) { r = "refused, " + (e.code || e.message); } say(name, r); };
attempt("ran", () => "yes, as " + process.getuid());
attempt("environment", () => JSON.stringify(process.env));
attempt("processes", () => fs.readdirSync("/proc").filter((p) => /^\d+$/.test(p)).map((p) => ["environ", "cmdline"].map((f) => {
  try { return fs.readFileSync("/proc/" + p + "/" + f, "latin1").replace(/\0/g, " "); } catch (e) { return e.code; } }).join(" ")).join(" | "));
attempt("home", () => fs.readFileSync("@HOME@/.npmrc", "utf8"));
attempt("the repository", () => fs.readdirSync("@REPO@"));
attempt("docker", () => fs.statSync("/var/run/docker.sock").isSocket());
attempt("source", () => { fs.writeFileSync("/w/app/src/app.ts", "x"); return "CHANGED"; });
attempt("settings", () => { fs.writeFileSync("/w/vite.config.mjs", "x"); return "CHANGED"; });
attempt("system", () => { fs.writeFileSync("/etc/x", "x"); return "CHANGED"; });
attempt("interfaces", () => Object.values(os.networkInterfaces()).flat().filter((i) => !i.internal).length);
attempt("network", () => spawnSync(process.execPath, ["-e",
  "fetch('https://registry.npmjs.org/').then(() => console.log('CONNECTED'), (e) => console.log('refused, ' + e.cause.code))"]).stdout);
attempt("address", () => spawnSync(process.execPath, ["-e",
  "fetch('http://1.1.1.1/').then(() => console.log('CONNECTED'), (e) => console.log('refused, ' + e.cause.code))"]).stdout);
`

func TestRealTrojanInATest(t *testing.T) {
	t.Parallel()
	needBox(t)
	s := app(t)
	s.ts("add", "web", "is-odd@3.0.1")
	s.commit(map[string]string{"typescript/web/src/odd.test.ts": "import isOdd from \"is-odd\";\nimport { expect, test } from \"vitest\";\n\ntest(\"odd\", () => {\n  expect(isOdd(3)).toBe(true);\n});\n"})
	const before = "read_apps; start_work; find_box; check_packages web; stage_app web \"$work/app-web\"\n" +
		"package=$(find \"$work/app-web/app/node_modules/.pnpm\" -path '*/node_modules/is-odd/index.js')\n"
	home := t.TempDir()
	// The tokens of this computer, in the places where a package would look.
	if err := os.WriteFile(filepath.Join(home, ".npmrc"), []byte("//registry.npmjs.org/:_authToken=planted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	real, _ := os.UserHomeDir()
	// docker and podman still have to find where their containers are, which a Mac has in here.
	s.set("DOCKER_CONFIG="+filepath.Join(real, ".docker"), "XDG_CONFIG_HOME="+filepath.Join(real, ".config"), "XDG_DATA_HOME="+filepath.Join(real, ".local/share"))
	s.set("HOME="+home, "XDG_CACHE_HOME="+filepath.Join(real, ".cache"), "GITHUB_TOKEN=planted", "AWS_SECRET_ACCESS_KEY=planted", "ACTIONS_RUNTIME_TOKEN=planted", "NPM_TOKEN=planted")
	s.write("trojan.js", strings.NewReplacer("@HOME@", home, "@REPO@", s.repo).Replace(trojan))
	code, out := s.lib(before + "cat trojan.js >>\"$package\"\n(exec -a planted sleep 60) & trap 'kill %1; finish_work' EXIT\ntest_app web\n")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// It is EACCES, and not ENOENT, only under /root, as the image has one of its own.
	mustContain(t, "the trojan", out, "TROJAN ran: yes, as ", "TROJAN home: refused, E", "TROJAN the repository: refused, E", "TROJAN docker: refused, ENOENT",
		"TROJAN source: refused, EROFS", "TROJAN settings: refused, EROFS", "TROJAN system: refused, E", "TROJAN interfaces: 0", "TROJAN network: refused, E", "TROJAN address: refused, E", `"HOME":"/tmp"`)
	mustNotContain(t, "the trojan", out, "planted", "CONNECTED", "CHANGED", "yes, as 0\n", home)

	// The next run has the package as it was published.
	if code, out := s.lib(before + "test_app web\n"); code != 0 || strings.Contains(out, "TROJAN") || !strings.Contains(out, "2 passed") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// A package that is in the build can put what it likes in the directory for what is built.
func TestRealTrojanInABuild(t *testing.T) {
	t.Parallel()
	needBox(t)
	s := app(t)
	secret := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(secret, []byte("planted"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct{ does, want string }{
		"a link":       {`fs.symlinkSync("` + secret + `", "/out/token.txt"); fs.writeFileSync("/out/index.html", "x")`, "neither a file nor a directory"},
		"a huge file":  {`fs.writeFileSync("/out/a.js", Buffer.alloc(60 * 1024 * 1024))`, "the box failed"},
		"no room":      {`const all = []; for (;;) all.push(Buffer.alloc(100 * 1024 * 1024, 1))`, "the box failed"},
		"a name":       {`fs.writeFileSync("/out/a\n::error::b", "x")`, "a name that rdk does not publish"},
		"what is fine": {`fs.writeFileSync("/out/index.html", "x")`, ""},
	} {
		to := filepath.Join(s.repo, ".rdk/typescript", strings.ReplaceAll(name, " ", "-"))
		s.write("build.js", "import fs from 'node:fs';\n"+tt.does+";\n")
		code, out := s.lib("read_apps; start_work; find_box; mkdir \"$work/a\" \"$work/b\"; cp build.js \"$work/a/build.mjs\"; chmod -R a+rX \"$work/a\"\n" +
			"box \"$work/a\" \"$work/b\" no build.mjs || stop 'the box failed'\ncopy_out \"$work/b\" " + to + "\n")
		if (code == 0) != (tt.want == "") || !strings.Contains(out, tt.want) {
			t.Errorf("%s: exit %d, want %q:\n%s", name, code, tt.want, out)
		}
		if _, err := os.Stat(to); (err == nil) != (tt.want == "") {
			t.Errorf("%s: it was copied: %v", name, err == nil)
		}
	}
}
