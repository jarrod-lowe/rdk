package typescript

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// files is an emitter that keeps what it gets.
type files struct {
	shared map[string]string
	seeds  map[string]map[string][]byte
}

func (files) Managed(string, []byte) error { return errors.New("it is the same for every app") }
func (files) Seed(string, []byte) error    { return errors.New("the unit is the directory") }
func (files) SeedExecutable(string, []byte) error {
	return errors.New("an app has nothing that runs by itself")
}
func (f files) Shared(p string, b []byte) error { f.shared[p] = string(b); return nil }
func (f files) SeedDir(p string, of map[string][]byte) error {
	f.seeds[p] = of
	return nil
}

func generated(t *testing.T, name string) files {
	t.Helper()
	return generatedFrom(t, map[string]any{"name": name})
}

func generatedFrom(t *testing.T, attrs map[string]any) files {
	t.Helper()
	out := files{map[string]string{}, map[string]map[string][]byte{}}
	// No module path: there may be no go.mod.
	if err := New().Generate(attrs, emit.Context{}, out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheStarterIsAWholeApp(t *testing.T) {
	got := generated(t, "web")
	starter := got.seeds["typescript/web"]
	if len(got.seeds) != 1 {
		t.Errorf("seeds = %v", got.seeds)
	}
	for _, want := range []string{".gitignore", "index.html", "package.json", "pnpm-lock.yaml", "tsconfig.json", "public/icon.svg", "src/main.ts", "src/app.ts", "src/app.test.ts"} {
		if starter[want] == nil {
			t.Errorf("there is no %s", want)
		}
	}
	for name, content := range starter {
		if strings.Contains(string(content), "@NAME@") || name == "gitignore" {
			t.Errorf("%s:\n%s", name, content)
		}
	}
	// It uses no package, and lists none of rdk's.
	var pkg map[string]any
	if err := json.Unmarshal(starter["package.json"], &pkg); err != nil || pkg["name"] != "web" || pkg["private"] != true || pkg["dependencies"] != nil || pkg["devDependencies"] != nil {
		t.Errorf("%v: %v", err, pkg)
	}
	if !strings.Contains(string(starter["pnpm-lock.yaml"]), "\n  .: {}\n") {
		t.Errorf("the lock file has packages:\n%s", starter["pnpm-lock.yaml"])
	}
	if !strings.Contains(string(starter["tsconfig.json"]), "../../rdk-managed/typescript/tsconfig.json") {
		t.Errorf("the editor does not get rdk's settings:\n%s", starter["tsconfig.json"])
	}
}

// Each app gets the same settings, so the order of the definitions is of no account.
func TestTheToolsAreTheSameForEveryApp(t *testing.T) {
	web, admin := generated(t, "web"), generated(t, "admin")
	if len(web.shared) == 0 {
		t.Fatal("there are no settings")
	}
	for p, content := range web.shared {
		if admin.shared[p] != content || !strings.HasPrefix(p, Dir+"/") {
			t.Errorf("%s is not the same for both, or is elsewhere", p)
		}
	}
}

// Every tool has one exact version, which the lock file has too, with a hash for everything.
func TestTheToolsAreAtExactVersions(t *testing.T) {
	tools, err := Tools()
	if err != nil || len(tools) == 0 {
		t.Fatalf("%v: %v", err, tools)
	}
	lock := generated(t, "web").shared["typescript/pnpm-lock.yaml"]
	for name, version := range tools {
		if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(version) || !strings.Contains(lock, "\n  "+name+"@"+version+":\n") {
			t.Errorf("%s is at %s, and the lock file has no such package", name, version)
		}
	}
	packages, _, _ := strings.Cut(lock, "\nsnapshots:\n")
	_, packages, _ = strings.Cut(packages, "\npackages:\n")
	n := len(regexp.MustCompile(`\n  [^ ]`).FindAllString(packages, -1))
	if hashes := strings.Count(packages, "resolution: {integrity: sha512-"); n == 0 || hashes != n {
		t.Errorf("%d packages, and %d hashes", n, hashes)
	}
}

// What protects from bad packages. The scripts' tests try each with a bad package.
func TestThePnpmSettings(t *testing.T) {
	got := generated(t, "web").shared["typescript/pnpm-workspace.yaml"]
	for _, want := range []string{"  default: https://registry.npmjs.org/", "minimumReleaseAge: 10080", "minimumReleaseAgeStrict: true", "ignoreScripts: true",
		"ignorePnpmfile: true", "blockExoticSubdeps: true", "trustLockfile: false", "pmOnFail: ignore", "packageImportMethod: copy"} {
		if !slices.Contains(strings.Split(got, "\n"), want) {
			t.Errorf("there is no line %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "minimumReleaseAgeExclude") || strings.Contains(got, "supportedArchitectures") {
		t.Error("the scripts add these, and pnpm refuses a setting that is there twice")
	}
}

func TestPackagesThatMayBeNew(t *testing.T) {
	pattern := regexp.MustCompile(packagePattern)
	for text, good := range map[string]bool{
		"react@19.2.9": true, "@types/react@19.3.4": true, "left-pad@1.0.0-rc.1": true, "a.b_c~d@0.0.1": true,
		"react": false, "react@latest": false, "react@^19.2.9": false, "react@19": false, "react@19.x": false, "react@*": false, "*": false,
		"react@19.2.9 || 1.0.0": false, "React@19.2.9": false, "../x@1.0.0": false, "@types@1.0.0": false, "react@npm:other@1.0.0": false,
		"react@19.2.9\n": false, "a@1.0.0'": false,
	} {
		if pattern.MatchString(text) != good {
			t.Errorf("%q: %v, want %v", text, !good, good)
		}
	}
	got := New().TypeScriptApp(map[string]any{"name": "web", "new_packages": []map[string]any{{"package": "react@19.2.9", "reason": "r"}}})
	if got.Name != "web" || !slices.Equal(got.NewPackages, []string{"react@19.2.9"}) {
		t.Errorf("%+v", got)
	}
	b, err := json.Marshal([]codecheck.TypeScriptApp{New().TypeScriptApp(map[string]any{"name": "web"}), got})
	if want := `[{"name":"web"},{"name":"web","new_packages":["react@19.2.9"]}]`; err != nil || string(b) != want {
		t.Errorf("%v: %s, want %s", err, b, want)
	}
}

func TestTheBucketOfAnApp(t *testing.T) {
	if app, ok := New().PublishedApp(map[string]any{"name": "web"}); ok {
		t.Errorf("an app without a bucket is published: %+v", app)
	}
	if refs := New().References(map[string]any{"name": "web"}); len(refs) != 0 {
		t.Errorf("%+v", refs)
	}
	for want, attrs := range map[int]map[string]any{
		30: {"name": "web", "bucket": "files"},
		7:  {"name": "web", "bucket": "files", "keep_old_files_days": 7},
	} {
		app, ok := New().PublishedApp(attrs)
		if !ok || app != (schema.PublishedApp{Name: "web", Bucket: "files", KeepOldFilesDays: want}) {
			t.Errorf("%v: %+v", attrs, app)
		}
	}
	refs := New().References(map[string]any{"name": "web", "bucket": "files"})
	if len(refs) != 1 || refs[0].Resource != "files" || refs[0].Output != "name" || refs[0].Kind != "s3-bucket" {
		t.Errorf("%+v", refs)
	}
}
