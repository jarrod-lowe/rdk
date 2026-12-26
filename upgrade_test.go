package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// previousRdk is the version that TestUpgradeFromThePreviousRdk upgrades from: the
// last release, or until there is one a commit of main, as `rdk version` prints it.
// Raise it after each release, and then empty notReadByThePreviousRdk.
const previousRdk = "v0.0.0-20261226103424-0c89a2035333"

// notReadByThePreviousRdk names each golden case that the previous rdk refuses, and
// why: it uses something new, or a definition had to be edited. The release notes
// must say the second. It is better to put something new in a case of its own, as a
// case here is not tested.
var notReadByThePreviousRdk = map[string]string{}

// TestUpgradeFromThePreviousRdk generates each golden project with the previous
// rdk, and applies this one over it. An upgrade must work, leave what a new project
// would get, keep the user's files, and give Terraform no reason to replace what is
// deployed: no address goes without a `moved` block, and no name changes.
//
// It sees names and addresses only. An attribute whose change replaces a resource
// shows in the pull request's plan, and in the list of changed files that this
// writes to the summary of the CI job.
func TestUpgradeFromThePreviousRdk(t *testing.T) {
	previous := installRdk(t, previousRdk)
	cases, err := os.ReadDir(filepath.Join("testdata", "golden"))
	if err != nil {
		t.Fatal(err)
	}
	unread := maps.Clone(notReadByThePreviousRdk)
	var summary strings.Builder
	fmt.Fprintf(&summary, "### What changes in an upgrade from rdk %s\n\n", previousRdk)
	for _, c := range cases {
		reason, isUnread := unread[c.Name()]
		delete(unread, c.Name())
		t.Run(c.Name(), func(t *testing.T) {
			upgraded, fresh := goldenProject(t, c.Name()), goldenProject(t, c.Name())

			cmd := exec.Command(previous, "apply")
			cmd.Dir = upgraded
			out, err := cmd.CombinedOutput()
			if isUnread {
				if err == nil {
					t.Fatal("the previous rdk reads this case: take it out of notReadByThePreviousRdk")
				}
				fmt.Fprintf(&summary, "- **%s**: not tested: %s\n", c.Name(), reason)
				return
			}
			if err != nil {
				t.Fatalf("rdk %s refuses this case, so its upgrade cannot be tested; see notReadByThePreviousRdk: %v\n%s", previousRdk, err, out)
			}
			before, beforeOutside, seeds := managed(t, upgraded), outsideTree(t, upgraded), seedTree(t, upgraded)

			res := applyNew(t, upgraded)
			if res.VersionChanged == nil || !strings.Contains(res.VersionChanged.Summary, "from "+previousRdk+" to ") {
				t.Errorf("the apply does not say that the version changed: %+v", res.VersionChanged)
			}
			applyNew(t, fresh)

			after, afterOutside := managed(t, upgraded), outsideTree(t, upgraded)
			if diff := cmp.Diff(managed(t, fresh), after); diff != "" {
				t.Errorf("an upgraded project differs from a new one (-new +upgraded):\n%s", diff)
			}
			if diff := cmp.Diff(outsideTree(t, fresh), afterOutside); diff != "" {
				t.Errorf("the files outside %s/ differ from a new project's (-new +upgraded):\n%s", apply.ManagedDir, diff)
			}
			if diff := cmp.Diff(executableFiles(t, filepath.Join(fresh, apply.ManagedDir)), executableFiles(t, filepath.Join(upgraded, apply.ManagedDir))); diff != "" {
				t.Errorf("the executable files differ from a new project's (-new +upgraded):\n%s", diff)
			}
			now := seedTree(t, upgraded)
			for _, p := range slices.Sorted(maps.Keys(seeds)) {
				if now[p] != seeds[p] {
					t.Errorf("the upgrade changed the user's %s", p)
				}
			}
			for _, problem := range replacements(t, before, after) {
				t.Error(problem)
			}

			changed := append(changedFiles(apply.ManagedDir+"/", before, after), changedFiles("", beforeOutside, afterOutside)...)
			fmt.Fprintf(&summary, "- **%s**: %d files\n", c.Name(), len(changed))
			for _, f := range changed {
				fmt.Fprintf(&summary, "  - %s\n", f)
			}
		})
	}
	for name := range unread {
		t.Errorf("notReadByThePreviousRdk names %q, which is not a golden case", name)
	}
	t.Log(summary.String())
	if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(summary.String()); err != nil {
			t.Fatal(err)
		}
	}
}

// installRdk installs a version of rdk as a user would, and returns its path. It
// fails, and never skips, if it cannot: a suite that passes without the upgrade
// says nothing about it. The module comes from GitHub and not from Go's proxy,
// which would keep a commit's version for ever.
func installRdk(t *testing.T, version string) string {
	t.Helper()
	const module = "github.com/jarrod-lowe/rdk"
	bin := t.TempDir()
	var out []byte
	var err error
	for range 3 { // the network can fail for a moment
		cmd := exec.Command("go", "install", module+"@"+version)
		cmd.Dir = bin // not this module's directory
		cmd.Env = append(os.Environ(), "GOBIN="+bin, "GOFLAGS=", "GOWORK=off", "GOPRIVATE="+module)
		if out, err = cmd.CombinedOutput(); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("cannot install rdk %s, which the upgrade test needs, in three tries. It needs git and the network, and a commit that is on GitHub: %v\n%s", version, err, out)
	}
	rdk := filepath.Join(bin, "rdk")
	got, err := exec.Command(rdk, "version").CombinedOutput()
	if want := "rdk version " + version; err != nil || strings.TrimSpace(string(got)) != want {
		t.Fatalf("the installed rdk says %q (%v), want %q", got, err, want)
	}
	return rdk
}

// goldenProject copies a golden case's own files, with its modules finished.
func goldenProject(t *testing.T, name string) string {
	t.Helper()
	work, src := t.TempDir(), filepath.Join("testdata", "golden", name)
	copyDir(t, filepath.Join(src, "rdk"), filepath.Join(work, "rdk"))
	if filled := filepath.Join(src, "filled"); dirExists(filled) {
		copyDir(t, filled, work)
	}
	if mod, err := os.ReadFile(filepath.Join(src, "go.mod")); err == nil {
		if err := os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return work
}

// applyNew applies this rdk, as a version that is newer than any.
func applyNew(t *testing.T, work string) apply.Result {
	t.Helper()
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	res, err := apply.Run(store, "v999.0.0")
	if err != nil {
		t.Fatalf("this rdk cannot apply over rdk %s: %v", previousRdk, err)
	}
	return res
}

func managed(t *testing.T, work string) map[string]string {
	t.Helper()
	return readTree(t, filepath.Join(work, apply.ManagedDir))
}

func changedFiles(prefix string, before, after map[string]string) []string {
	var out []string
	for p, content := range before {
		if now, ok := after[p]; !ok {
			out = append(out, prefix+p+" (removed)")
		} else if now != content {
			out = append(out, prefix+p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			out = append(out, prefix+p+" (new)")
		}
	}
	slices.Sort(out)
	return out
}

// replacements says what in the Terraform of one generated tree would make
// Terraform destroy something of an earlier one.
func replacements(t *testing.T, before, after map[string]string) []string {
	t.Helper()
	var out []string
	old, _ := addresses(t, before)
	now, moved := addresses(t, after)
	for _, a := range slices.Sorted(maps.Keys(old)) {
		if !now[a] && !moved[strings.TrimSuffix(a, "[each]")] {
			out = append(out, a+" is gone, with no `moved` block: Terraform would destroy it")
		}
	}
	for _, p := range slices.Sorted(maps.Keys(before)) {
		if dir, file := path.Split(p); dir != "terraform/environments/" || !strings.HasSuffix(file, ".tfvars.json") {
			continue
		}
		oldNames, newNames := physicalNames(t, p, before[p]), physicalNames(t, p, after[p])
		for _, key := range slices.Sorted(maps.Keys(oldNames)) {
			if newNames[key] != oldNames[key] {
				out = append(out, fmt.Sprintf("%s: %s was %q and is %q: Terraform would replace what has it", p, key, oldNames[key], newNames[key]))
			}
		}
	}
	return out
}

// addresses returns the resources and module calls in a generated tree, each with
// its directory, as "terraform/modules/lambda: aws_lambda_function.this", and what
// its `moved` blocks move from. One with for_each ends in [each], as to add or
// remove that changes the address too. (Terraform follows a new count by itself.)
func addresses(t *testing.T, tree map[string]string) (all, moved map[string]bool) {
	t.Helper()
	all, moved = map[string]bool{}, map[string]bool{}
	schema := &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{
		{Type: "resource", LabelNames: []string{"type", "name"}},
		{Type: "module", LabelNames: []string{"name"}},
		{Type: "moved"},
	}}
	inBlock := &hcl.BodySchema{Attributes: []hcl.AttributeSchema{{Name: "for_each"}, {Name: "from"}}}
	for p, content := range tree {
		read := hclparse.NewParser().ParseHCL
		if strings.HasSuffix(p, ".tf.json") {
			read = hclparse.NewParser().ParseJSON
		} else if !strings.HasSuffix(p, ".tf") {
			continue
		}
		f, diags := read([]byte(content), p)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		body, _, diags := f.Body.PartialContent(schema)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		dir := path.Dir(p) + ": "
		for _, b := range body.Blocks {
			attrs, _, diags := b.Body.PartialContent(inBlock)
			if diags.HasErrors() {
				t.Fatal(diags)
			}
			if b.Type == "moved" {
				if from := attrs.Attributes["from"]; from != nil {
					r := from.Expr.Range()
					moved[dir+strings.Trim(content[r.Start.Byte:r.End.Byte], `"`)] = true
				}
				continue
			}
			a := strings.Join(b.Labels, ".")
			if b.Type == "module" {
				a = "module." + a
			}
			if attrs.Attributes["for_each"] != nil {
				a += "[each]"
			}
			all[dir+a] = true
		}
	}
	return all, moved
}

// physicalNames flattens what an environment's variables file gives as names, and
// the path of its roles, which a role cannot change either.
func physicalNames(t *testing.T, file, content string) map[string]string {
	t.Helper()
	if content == "" {
		return nil
	}
	var doc struct {
		Names map[string]map[string]string `json:"names"`
		Roles struct {
			Path string `json:"path"`
		} `json:"roles"`
	}
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	out := map[string]string{"roles.path": doc.Roles.Path}
	for resource, names := range doc.Names {
		for key, name := range names {
			out["names."+resource+"."+key] = name
		}
	}
	return out
}

func TestReplacementsAreFound(t *testing.T) {
	const module, vars = "terraform/modules/x/main.tf", "terraform/environments/dev.tfvars.json"
	before := map[string]string{
		module:                   "resource \"aws_x\" \"a\" {}\nresource \"aws_x\" \"b\" {\n  for_each = var.b\n}\ndata \"aws_y\" \"c\" {}\n",
		"terraform/main.tf.json": `{"module": {"jobs": {"source": "./modules/x"}}, "resource": {"terraform_data": {"check": {}}}}`,
		vars:                     `{"names": {"jobs": {"name": "acme-dev-jobs"}}, "roles": {"path": "/rdk/acme/dev/"}}`,
	}
	with := func(p, old, new string) map[string]string {
		m := maps.Clone(before)
		if !strings.Contains(m[p], old) {
			t.Fatalf("%s lacks %q", p, old)
		}
		m[p] = strings.Replace(m[p], old, new, 1)
		return m
	}
	for name, tt := range map[string]struct {
		after map[string]string
		want  string // empty: nothing is replaced
	}{
		"nothing":              {before, ""},
		"a data source":        {with(module, `data "aws_y" "c" {}`, ""), ""},
		"a new resource":       {with(module, `data "aws_y" "c" {}`, `resource "aws_x" "d" {}`), ""},
		"a renamed resource":   {with(module, `"a"`, `"z"`), "x: aws_x.a is gone"},
		"moved":                {with(module, `resource "aws_x" "a" {}`, "resource \"aws_x\" \"z\" {}\nmoved {\n  from = aws_x.a\n  to   = aws_x.z\n}"), ""},
		"for_each is new":      {with(module, `"a" {}`, "\"a\" {\n  for_each = var.a\n}"), "x: aws_x.a is gone"},
		"for_each is gone":     {with(module, "for_each = var.b", ""), "x: aws_x.b[each] is gone"},
		"a module call":        {with("terraform/main.tf.json", `"jobs"`, `"work"`), "terraform: module.jobs is gone"},
		"a module call, moved": {with("terraform/main.tf.json", `{"module": {"jobs"`, `{"moved": [{"from": "module.jobs", "to": "module.work"}], "module": {"work"`), ""},
		"a root resource":      {with("terraform/main.tf.json", `"check"`, `"guard"`), "terraform: terraform_data.check is gone"},
		"a name":               {with(vars, "acme-dev-jobs", "acme-jobs-dev"), `names.jobs.name was "acme-dev-jobs"`},
		"the path of roles":    {with(vars, "/rdk/acme/dev/", "/acme/dev/"), "roles.path was"},
	} {
		t.Run(name, func(t *testing.T) {
			got := replacements(t, before, tt.after)
			if tt.want == "" && len(got) > 0 || tt.want != "" && (len(got) != 1 || !strings.Contains(got[0], tt.want)) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
