package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

var update = flag.Bool("update", false, "rewrite golden 'want' trees from current output")

// readTree loads every file under root into relpath->string.
func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		tree[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// executableFiles lists, sorted, the files under root with an executable bit
// set. git records exactly this one bit (100755 versus 100644), so it is the
// only mode a want/ tree can carry, and it is compared alongside the content:
// a script that generates without its bit passes nothing and fails only when
// someone runs it. A want/ file's bit is the expected output: -update writes
// it from the generated tree (writeTree), and a plain checkout restores it
// from git. Windows is not a target, so the permission bits are meaningful.
func executableFiles(t *testing.T, root string) []string {
	t.Helper()
	var exe []string
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil // a case with no want-seeds promises no seeds
	}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o111 != 0 {
			rel, _ := filepath.Rel(root, p)
			exe = append(exe, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(exe)
	return exe
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	for rel, content := range readTree(t, src) {
		p := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// copyDefinitions copies what a golden case has people write: its definitions, and any
// OpenAPI document that they name, or that rdk fetch has got for them.
func copyDefinitions(t *testing.T, caseDir, work string) {
	t.Helper()
	copyDir(t, filepath.Join(caseDir, "rdk"), filepath.Join(work, "rdk"))
	for _, name := range []string{"api", "workflows", schema.FetchedDir, schema.SchemasDir} {
		if dir := filepath.Join(caseDir, name); dirExists(dir) {
			copyDir(t, dir, filepath.Join(work, name))
		}
	}
}

// seedTree returns the files apply seeded into the work directory: everything
// outside the definitions, rdk's own directories and the fixtures: go.mod, api/, workflows/, schemas/ and rdk-fetched/.
func seedTree(t *testing.T, work string) map[string]string {
	t.Helper()
	seeds := map[string]string{}
	outside := outsideTree(t, work)
	for rel, content := range readTree(t, work) {
		top, _, _ := strings.Cut(rel, "/")
		if top == apply.DefsDir || top == apply.ManagedDir || top == ".rdk" || top == "api" || top == "workflows" || top == schema.FetchedDir || top == schema.SchemasDir || rel == "go.mod" {
			continue
		}
		if _, ok := outside[rel]; ok {
			continue // rdk's own file outside the managed dir, not a seed
		}
		seeds[rel] = content
	}
	return seeds
}

// outsideTree returns the rdk-owned files at repo-root paths (DD-14 outside
// files, such as .github/workflows/rdk.yml): exactly the files the manifest
// lists. A case's want-outside/ holds them. It also checks the manifest's
// hash for each against the file on disk, since recording that hash is what
// makes the file reconcilable on the next apply.
func outsideTree(t *testing.T, work string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(work, apply.ManagedDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	tree := map[string]string{}
	for rel, hash := range m.OutsideFiles {
		content, err := os.ReadFile(filepath.Join(work, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("manifest lists %s: %v", rel, err)
		}
		if manifest.Hash(content) != hash {
			t.Errorf("manifest hash for %s does not match the file on disk", rel)
		}
		tree[rel] = string(content)
	}
	return tree
}

// writeTree replaces dir with the given files; it removes dir when there are none.
// Files named in executable are written 0o755, the rest 0o644, so that -update
// records the executable bit that git will then track.
func writeTree(t *testing.T, dir string, tree map[string]string, executable []string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	for rel, content := range tree {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if slices.Contains(executable, rel) {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		// WriteFile's mode is masked by the umask; the bit must be exact.
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
}

// TestGoldenTreesSeparateOutsideFilesFromSeeds shows the golden helpers treat a
// repo-root file the manifest lists as an outside file (want-outside/) and not
// a seed (want-seeds/). No golden case generates one yet, so the real Store
// writes one here.
func TestGoldenTreesSeparateOutsideFilesFromSeeds(t *testing.T) {
	work := t.TempDir()
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	const wf = ".github/workflows/rdk.yml"
	set := repofs.NewFileSet()
	set.AllowOutside(wf)
	if err := set.Bytes(repofs.AtRepoRoot(wf), []byte("name: x\n")); err != nil {
		t.Fatal(err)
	}
	if err := set.Seed(repofs.AtRepoRoot("hooks/pre-build"), []byte("#!/bin/sh\n")); err != nil {
		t.Fatal(err)
	}
	m := manifest.Manifest{RdkVersion: "golden", OutsideFiles: map[string]string{wf: manifest.Hash([]byte("name: x\n"))}}
	if err := set.JSON(repofs.Managed("manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	if err := store.Materialize(apply.ManagedDir, set); err != nil {
		t.Fatal(err)
	}
	if got, want := outsideTree(t, work), map[string]string{wf: "name: x\n"}; !cmp.Equal(got, want) {
		t.Errorf("outside tree = %v, want %v", got, want)
	}
	if got, want := seedTree(t, work), map[string]string{"hooks/pre-build": "#!/bin/sh\n"}; !cmp.Equal(got, want) {
		t.Errorf("seed tree = %v, want %v", got, want)
	}
	// The workflow is not a script: it is written 0o644.
	if got := seedExecutables(t, work, outsideTree(t, work)); len(got) != 0 {
		t.Errorf("outside executables = %v, want none", got)
	}
}

// TestGolden applies each case's definitions and compares the result with
// want/ (the managed tree) and want-seeds/ (the files seeded at repo-root
// paths). A case that generates Go code needs a go.mod for its module path:
// a case provides one by putting a go.mod fixture in its directory, which is
// copied into the work directory. A fixture beats generating one in the test
// because the module path it holds is then visible next to the want trees it
// ends up in.
func TestGolden(t *testing.T) {
	cases, err := os.ReadDir("testdata/golden")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name(), func(t *testing.T) {
			caseDir := filepath.Join("testdata", "golden", c.Name())
			work := t.TempDir()
			if err := os.MkdirAll(filepath.Join(work, "rdk"), 0o755); err != nil {
				t.Fatal(err)
			}
			copyDefinitions(t, caseDir, work)
			if mod, err := os.ReadFile(filepath.Join(caseDir, "go.mod")); err == nil {
				if err := os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			// Golden output must not depend on the dev's build, so the
			// version is fixed.
			store, err := repofs.New(work)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := apply.Run(store, "golden"); err != nil {
				t.Fatalf("apply: %v", err)
			}
			got := readTree(t, filepath.Join(work, apply.ManagedDir))
			gotExec := executableFiles(t, filepath.Join(work, apply.ManagedDir))

			gotSeeds := seedTree(t, work)
			gotSeedsExec := seedExecutables(t, work, gotSeeds)

			gotOutside := outsideTree(t, work)
			gotOutsideExec := seedExecutables(t, work, gotOutside)

			wantDir := filepath.Join(caseDir, "want")
			wantSeedsDir := filepath.Join(caseDir, "want-seeds")
			wantOutsideDir := filepath.Join(caseDir, "want-outside")
			if *update {
				writeTree(t, wantDir, got, gotExec)
				writeTree(t, wantSeedsDir, gotSeeds, gotSeedsExec)
				writeTree(t, wantOutsideDir, gotOutside, gotOutsideExec)
				t.Logf("updated %s, %s and %s", wantDir, wantSeedsDir, wantOutsideDir)
				return
			}
			// No want-outside directory means the case promises no files
			// outside the managed dir.
			wantOutside := map[string]string{}
			if _, err := os.Stat(wantOutsideDir); err == nil {
				wantOutside = readTree(t, wantOutsideDir)
			}
			// Without the versions that Dependabot raises: see versions_test.go.
			want, err := withoutVersions(readTree(t, wantDir), wantOutside)
			if err != nil {
				t.Fatalf("%s: %v (go test -run TestGolden -update)", wantDir, err)
			}
			generated, err := withoutVersions(got, gotOutside)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(want, generated); diff != "" {
				t.Errorf("generated tree differs from golden (-want +got):\n%s\n(review the change, then: go test -run TestGolden -update)", diff)
			}
			if diff := cmp.Diff(executableFiles(t, wantDir), gotExec); diff != "" {
				t.Errorf("executable files differ from golden (-want +got):\n%s\n(review the change, then: go test -run TestGolden -update)", diff)
			}
			// No want-seeds directory means the case promises to seed nothing.
			wantSeeds := map[string]string{}
			if _, err := os.Stat(wantSeedsDir); err == nil {
				wantSeeds = readTree(t, wantSeedsDir)
			}
			if diff := cmp.Diff(wantSeeds, gotSeeds); diff != "" {
				t.Errorf("seeded files differ from golden (-want +got):\n%s\n(review the change, then: go test -run TestGolden -update)", diff)
			}
			if diff := cmp.Diff(executableFiles(t, wantSeedsDir), gotSeedsExec); diff != "" {
				t.Errorf("executable seeds differ from golden (-want +got):\n%s\n(review the change, then: go test -run TestGolden -update)", diff)
			}

			if diff := cmp.Diff(withoutActionVersions(wantOutside), withoutActionVersions(gotOutside)); diff != "" {
				t.Errorf("outside files differ from golden (-want +got):\n%s\n(review the change, then: go test -run TestGolden -update)", diff)
			}
			if diff := cmp.Diff(executableFiles(t, wantOutsideDir), gotOutsideExec); diff != "" {
				t.Errorf("executable outside files differ from golden (-want +got):\n%s\n(review the change, then: go test -run TestGolden -update)", diff)
			}

			// A module of the user's must have the outputs its definition declares
			// before rdk applies again, so the author writes them now.
			if filled := filepath.Join(caseDir, "filled"); dirExists(filled) {
				copyDir(t, filled, work)
				gotSeeds = seedTree(t, work)
			}

			// Idempotence (DD-1): applying again must change nothing, seeds
			// included.
			if _, err := apply.Run(store, "golden"); err != nil {
				t.Fatalf("second apply: %v", err)
			}
			again := readTree(t, filepath.Join(work, apply.ManagedDir))
			if diff := cmp.Diff(got, again); diff != "" {
				t.Errorf("apply is not idempotent (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(gotExec, executableFiles(t, filepath.Join(work, apply.ManagedDir))); diff != "" {
				t.Errorf("a second apply changed the executable files (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(gotOutside, outsideTree(t, work)); diff != "" {
				t.Errorf("a second apply changed the outside files (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(gotSeeds, seedTree(t, work)); diff != "" {
				t.Errorf("a second apply changed the seeds (-first +second):\n%s", diff)
			}

			// Seeds are the user's once created: an edit must survive apply.
			for rel := range gotSeeds {
				edited := gotSeeds[rel] + "// edited by the user\n"
				if err := os.WriteFile(filepath.Join(work, filepath.FromSlash(rel)), []byte(edited), 0o644); err != nil {
					t.Fatal(err)
				}
				if _, err := apply.Run(store, "golden"); err != nil {
					t.Fatalf("apply after editing %s: %v", rel, err)
				}
				b, err := os.ReadFile(filepath.Join(work, filepath.FromSlash(rel)))
				if err != nil || string(b) != edited {
					t.Errorf("apply overwrote the edited seed %s (err %v)", rel, err)
				}
				break // one is enough: every seed goes through the same create-once path
			}
		})
	}
}

// seedExecutables is executableFiles for the seeded files only, which are
// mixed into work with the definitions and rdk's own directories.
func seedExecutables(t *testing.T, work string, seeds map[string]string) []string {
	t.Helper()
	var exe []string
	for _, rel := range executableFiles(t, work) {
		if _, ok := seeds[rel]; ok {
			exe = append(exe, rel)
		}
	}
	return exe
}

// TestGoldenComparesTheExecutableBit shows that the want/ comparison notices a
// mode mismatch, and that -update's writer records the bit it reads back. No
// golden case generates an executable yet, so the real Store writes one here
// and a want tree is built by hand.
func TestGoldenComparesTheExecutableBit(t *testing.T) {
	work := t.TempDir()
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	set := repofs.NewFileSet()
	if err := set.Executable(repofs.Managed("bootstrap/run.sh"), []byte("#!/bin/sh\n")); err != nil {
		t.Fatal(err)
	}
	if err := set.Bytes(repofs.Managed("README.md"), []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if err := store.Materialize(apply.ManagedDir, set); err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join(work, apply.ManagedDir)
	got := readTree(t, managed)
	gotExec := executableFiles(t, managed)
	if want := []string{"bootstrap/run.sh"}; !slices.Equal(gotExec, want) {
		t.Fatalf("generated executables = %v, want %v", gotExec, want)
	}

	// What -update writes is what the comparison then accepts.
	updated := filepath.Join(t.TempDir(), "want")
	writeTree(t, updated, got, gotExec)
	if diff := cmp.Diff(executableFiles(t, updated), gotExec); diff != "" {
		t.Errorf("-update's tree does not carry the bit back (-want +got):\n%s", diff)
	}

	// A want tree whose bit differs (a script committed as 100644) is a
	// failure, and so is the reverse.
	stale := filepath.Join(t.TempDir(), "want")
	writeTree(t, stale, got, nil)
	if cmp.Diff(executableFiles(t, stale), gotExec) == "" {
		t.Error("a want tree lacking the executable bit compared equal")
	}
	extra := filepath.Join(t.TempDir(), "want")
	writeTree(t, extra, got, []string{"bootstrap/run.sh", "README.md"})
	if cmp.Diff(executableFiles(t, extra), gotExec) == "" {
		t.Error("a want tree with an extra executable bit compared equal")
	}
}

// TestTerraformValidate is a local smoke test; skipped when terraform (or
// tofu) isn't installed. It needs network for provider download, so it is
// not part of the deterministic core suite. It runs over every golden case
// that produces Terraform modules.
func TestTerraformValidate(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	cases, err := os.ReadDir("testdata/golden")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name(), func(t *testing.T) {
			t.Parallel()
			work := t.TempDir()
			os.MkdirAll(filepath.Join(work, "rdk"), 0o755)
			copyDefinitions(t, filepath.Join("testdata", "golden", c.Name()), work)
			if mod, err := os.ReadFile(filepath.Join("testdata", "golden", c.Name(), "go.mod")); err == nil {
				os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644)
			}
			store, err := repofs.New(work)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := apply.Run(store, "golden"); err != nil {
				t.Fatal(err)
			}
			tfDir := filepath.Join(work, apply.ManagedDir, "terraform")
			if _, err := os.Stat(filepath.Join(tfDir, "main.tf.json")); err != nil {
				t.Fatalf("no terraform generated: %v", err)
			}
			// A module of the user's has its outputs commented out until its
			// author writes them, so filled/ is what an author would write, over
			// the skeleton: the skeleton's variables must fit the call as they are.
			if filled := filepath.Join("testdata", "golden", c.Name(), "filled"); dirExists(filled) {
				copyDir(t, filled, work)
				if skeleton := filepath.Join(work, "terraform"); dirExists(skeleton) { // filled/ can be Go alone
					cmd := exec.Command(tf, "fmt", "-check", "-diff", "-recursive", skeleton)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Errorf("the skeleton is not formatted: %v\n%s", err, out)
					}
				}
			}
			// Finding (terraform 1.x, checked by hand): validate does not need
			// the zip. filebase64sha256(var.zip_path) is not evaluated at
			// validate time, so no placeholder is written; plan and apply do
			// need the real zip, which the build step provides.
			initTerraform(t, tf, tfDir, "-backend=false")
			runTerraform(t, tf, tfDir, "validate", "-no-color")
		})
	}
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// TestTerraformRefusesAMissingOrMalformedDeployment proves the account guard
// fails closed with the real terraform: a plan with no `deployment` variable, or
// with an empty, short or non-numeric account, or a malformed region, stops at
// the variable, before the provider is configured, so no credentials are used
// and nothing can run against an account other than the deployment's. (The
// valid case is checked with `terraform console`, which evaluates the same
// variable validation without a provider.) Like TestTerraformValidate it fails,
// not skips, without terraform. It also proves the first plan's empty-state
// override (plan.sh's backend_override.tf.json) still initialises against the
// data-free backend block.
func TestTerraformRefusesAMissingOrMalformedDeployment(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	work := t.TempDir()
	os.MkdirAll(filepath.Join(work, "rdk"), 0o755)
	copyDir(t, filepath.Join("testdata", "golden", "environments", "rdk"), filepath.Join(work, "rdk"))
	if mod, err := os.ReadFile(filepath.Join("testdata", "golden", "environments", "go.mod")); err == nil {
		os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644)
	}
	// The case's own bucket is account-local, the default; this one is not.
	if err := os.WriteFile(filepath.Join(work, "rdk", "archive.yaml"), []byte("kind: s3-bucket\nname: archive\ndescription: Archive\naccount_local: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	tfDir := filepath.Join(work, apply.ManagedDir, "terraform")
	// The first plan's override, exactly as plan.sh writes it: a local backend
	// replaces the (empty) s3 block, so nothing reaches the state bucket.
	if err := os.WriteFile(filepath.Join(tfDir, "backend_override.tf.json"), []byte(`{"terraform":{"backend":{"local":{}}}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	initTerraform(t, tf, tfDir)
	runTerraform(t, tf, tfDir, "workspace", "select", "-or-create", "dev")
	// From here each case has a copy of the directory, so that they can run at once.
	deploymentTo := func(account, region, topic string) string {
		p := filepath.Join(t.TempDir(), "deployment.tfvars.json")
		b, _ := json.Marshal(map[string]any{"deployment": map[string]string{"account": account, "region": region, "alarm_topic": topic}})
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	deployment := func(account, region string) string {
		return deploymentTo(account, region, "arn:aws:sns:ap-southeast-2:123456789012:on-call")
	}
	planArgs := func(extra ...string) []string {
		return append([]string{"plan", "-input=false", "-refresh=false", "-lock=false", "-no-color", "-var-file=environments/dev.tfvars.json"}, extra...)
	}
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"no deployment variable", planArgs(), "No value for required variable"},
		{"empty account", planArgs("-var-file=" + deployment("", "ap-southeast-2")), "twelve digits"},
		{"short account", planArgs("-var-file=" + deployment("12345", "ap-southeast-2")), "twelve digits"},
		{"account with a newline", planArgs("-var-file=" + deployment("123456789012\n", "ap-southeast-2")), "twelve digits"},
		{"non-numeric account", planArgs("-var-file=" + deployment("12345678901a", "ap-southeast-2")), "twelve digits"},
		{"empty region", planArgs("-var-file=" + deployment("123456789012", "")), "region"},
		{"region with a space", planArgs("-var-file=" + deployment("123456789012", "eu west-1")), "region"},
		{"a topic that is no ARN", planArgs("-var-file=" + deploymentTo("123456789012", "ap-southeast-2", "on-call")), "topic"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, err := terraformOutput(terraformCommand(tf, cloneTerraform(t, tfDir), c.args...))
			if err == nil {
				t.Fatalf("plan succeeded:\n%s", out)
			}
			if !strings.Contains(out, c.want) {
				t.Errorf("output lacks %q:\n%s", c.want, out)
			}
			// It stopped at the variable: the provider was never configured.
			for _, not := range []string{"credentials", "ExpiredToken", "InvalidClientTokenId", "forbidden account"} {
				if strings.Contains(out, not) {
					t.Errorf("the plan got as far as the provider (%q):\n%s", not, out)
				}
			}
		})
	}
	// The generated module input is what fills a global name's placeholder: the
	// expression is read from the generated main.tf.json, not rewritten here, and
	// evaluated by terraform with the deployment's account.
	t.Run("bucket names take the deployment's account and region", func(t *testing.T) {
		t.Parallel()
		tfDir := cloneTerraform(t, tfDir)
		b, err := os.ReadFile(filepath.Join(tfDir, "main.tf.json"))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Module map[string]map[string]any `json:"module"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		nameOf := func(module string) string {
			expr, _ := doc.Module[module]["name"].(string)
			inner, ok := strings.CutPrefix(expr, "${")
			if !ok || !strings.HasSuffix(inner, "}") {
				t.Fatalf("the %s module's name input is %q, not an expression", module, expr)
			}
			return strings.TrimSuffix(inner, "}")
		}
		for _, d := range []struct{ account, region string }{{"123456789012", "ap-southeast-2"}, {"999999999999", "us-east-1"}} {
			modules := []string{"photos", "archive", "thumbnailer"}
			want := []string{
				"demo-dev-photos-" + d.account + "-" + d.region + "-an",
				"demo-dev-archive-" + d.account,
				"demo-dev-thumbnailer", // it holds no placeholder, so it comes through unchanged
			}
			var exprs []string
			for _, m := range modules {
				exprs = append(exprs, nameOf(m))
			}
			// One console for all of them. It prints only its last answer when it is
			// not on a terminal, so they are one expression: a string that holds JSON.
			out := terraformConsole(t, tf, tfDir, "jsonencode(["+strings.Join(exprs, ", ")+"])", "environments/dev.tfvars.json", deployment(d.account, d.region))
			var encoded string
			var got []string
			if err := json.Unmarshal([]byte(out), &encoded); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if err := json.Unmarshal([]byte(encoded), &got); err != nil {
				t.Fatalf("%v: %s", err, encoded)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("the names of %v in account %s, %s (-want +got):\n%s", modules, d.account, d.region, diff)
			}
		}
	})
	// The README's "Deploying by hand" commands write the deployment variable
	// file: run them as written, against a fake deployment JSON, and give the
	// result to terraform. A file without a .json extension is parsed as HCL.
	t.Run("the README's variable file is one terraform reads", func(t *testing.T) {
		t.Parallel()
		jq, err := exec.LookPath("jq")
		if err != nil {
			t.Skip("jq is not installed")
		}
		readme, err := os.ReadFile(filepath.Join(work, apply.ManagedDir, "README.md"))
		if err != nil {
			t.Fatal(err)
		}
		_, after, ok := strings.Cut(string(readme), "## Deploying by hand")
		if !ok {
			t.Fatal("the README has no Deploying by hand section")
		}
		var lines []string
		for _, l := range strings.Split(after, "\n") {
			if strings.HasPrefix(l, "vars=") || strings.HasPrefix(l, "jq -e ") {
				lines = append(lines, l)
			}
		}
		if len(lines) != 2 {
			t.Fatalf("want the vars= and jq -e lines of the README, got %q", lines)
		}
		dep := filepath.Join(t.TempDir(), "d.json")
		if err := os.WriteFile(dep, []byte(`{"repository":"acme/app","repository_id":"222","owner_id":"111","environments":{"dev":{"account":"123456789012","region":"ap-southeast-2","alarm_topic":"arn:aws:sns:ap-southeast-2:123456789012:on-call"}}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		script := "set -e\ndeployment=" + dep + "\nenv=dev\n" + strings.Join(lines, "\n") + "\nprintf %s \"$vars\"\n"
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(jq)+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("the README's commands failed: %v\n%s", err, out)
		}
		vars := strings.TrimSpace(string(out))
		var written struct {
			Deployment struct{ Repository map[string]string }
		}
		if err := json.Unmarshal(mustRead(t, vars), &written); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(map[string]string{"owner": "acme", "owner_id": "111", "name": "app", "id": "222"}, written.Deployment.Repository); diff != "" {
			t.Errorf("the repository (-want +got):\n%s", diff)
		}
		if got := terraformConsole(t, tf, cloneTerraform(t, tfDir), "var.deployment.account", "environments/dev.tfvars.json", vars); got != `"123456789012"` {
			t.Errorf("var.deployment.account = %s", got)
		}
	})
	t.Run("a valid deployment passes the variable", func(t *testing.T) {
		t.Parallel()
		if got := terraformConsole(t, tf, cloneTerraform(t, tfDir), "var.deployment.account", "environments/dev.tfvars.json", deployment("123456789012", "ap-southeast-2")); got != `"123456789012"` {
			t.Errorf("a valid deployment was refused: %s", got)
		}
		// An environment whose alarms send nothing has no topic (DD-58).
		if got := terraformConsole(t, tf, cloneTerraform(t, tfDir), "var.deployment.alarm_topic", "environments/dev.tfvars.json", deploymentTo("123456789012", "ap-southeast-2", "")); got != `""` {
			t.Errorf("a deployment without a topic was refused: %s", got)
		}
	})
}

// terraformConsole evaluates one expression in dir, with the given variable
// files.
func terraformConsole(t *testing.T, tf, dir, expr string, varFiles ...string) string {
	t.Helper()
	args := []string{"console", "-no-color"}
	for _, f := range varFiles {
		args = append(args, "-var-file="+f)
	}
	cmd := terraformCommand(tf, dir, args...)
	cmd.Stdin = strings.NewReader(expr + "\n")
	out, err := terraformOutput(cmd)
	if err != nil {
		t.Fatalf("terraform console %q: %v\n%s", expr, err, out)
	}
	return strings.TrimSpace(out)
}

// goTool runs the same go that is running this test, in dir, with a
// controlled environment: the developer's own (GOENV, GOPROXY and GOPRIVATE
// must keep working for module downloads) but with GOFLAGS emptied and
// GOWORK=off, so neither a personal -mod/-race setting nor a parent go.work
// changes what these tests prove. extraEnv is appended last and wins.
//
// "The same go" is exec.LookPath("go"): `go test` puts its own GOROOT/bin
// first on PATH, so this is the toolchain under test. PATH is then pinned to
// that go's directory for the child too, because the generated build program
// itself runs "go" from PATH. It returns the combined output.
func goTool(t *testing.T, dir string, extraEnv []string, args ...string) (string, error) {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go is not on PATH: %v", err)
	}
	cmd := exec.Command(goBin, args...)
	cmd.Dir = dir
	env := append(os.Environ(),
		"GOFLAGS=",
		"GOWORK=off",
		"PATH="+filepath.Dir(goBin)+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	cmd.Env = append(env, extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// mustGo is goTool that fails the test, showing the subprocess output.
func mustGo(t *testing.T, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	out, err := goTool(t, dir, extraEnv, args...)
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// lambdaModule copies the Lambda golden case into a fresh temporary module,
// adds any extra definitions (file name -> YAML), writes the go.mod that
// `rdk init --module example.com/svc` would, and runs a real apply. It stops
// before `go mod tidy`, so callers choose whether the module is tidy.
func lambdaModule(t *testing.T, extraDefs map[string]string) string {
	t.Helper()
	work := t.TempDir()
	rdkDir := filepath.Join(work, apply.DefsDir)
	if err := os.MkdirAll(rdkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyDir(t, filepath.Join("testdata", "golden", "lambda", "rdk"), rdkDir)
	for name, yaml := range extraDefs {
		if err := os.WriteFile(filepath.Join(rdkDir, name), []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "go.mod"), []byte("module example.com/svc\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	return work
}

// awsPairDefs returns lambda definitions that between them use every entry of
// the AWS type table as an input and as an output at least once (input i is
// paired with output i+1, wrapping), plus the two regression shapes: a dashed
// name, and a lambda named "events" taking an AWS type (its package name
// would collide with the events import if the import were not aliased).
func awsPairDefs() map[string]string {
	def := func(name, in, out string) string {
		return fmt.Sprintf("kind: lambda\nname: %s\ndescription: Smoke test\ninput: { %s }\noutput: { %s }\n", name, in, out)
	}
	defs := map[string]string{}
	names := lambda.AWSTypeNames()
	for i, in := range names {
		out := names[(i+1)%len(names)]
		name := fmt.Sprintf("pair-%d", i)
		defs[name+".yaml"] = def(name, "aws: "+in, "aws: "+out)
	}
	defs["events.yaml"] = def("events", "aws: S3Event", "aws: SNSEvent")
	defs["my-dashed-fn.yaml"] = def("my-dashed-fn", "type: DashedIn", "type: DashedOut")
	return defs
}

// The Lambda smoke tests below shell out to go and download modules, so they
// need network access and take a while. Like TestTerraformValidate they fail,
// never skip, when that is unavailable: the suite must not pass without
// proving that the generated code compiles and builds. They are not guarded
// by -short for the same reason (the repo has no -short guards at all).

// TestGeneratedLambdaCompiles applies the golden Lambda plus one lambda per
// AWS type pairing in a single temporary module (so tidy downloads once), then
// tidies, vets and cross-compiles everything for the Lambda target.
func TestGeneratedLambdaCompiles(t *testing.T) {
	t.Parallel()
	defs := awsPairDefs()
	work := lambdaModule(t, defs)

	// Every AWS type must really be exercised, both ways.
	gen := string(mustRead(t, filepath.Join(work, apply.ManagedDir, "lambda", "events", "main.go")))
	if !strings.Contains(gen, "S3Event") {
		t.Fatalf("events lambda does not use its AWS type:\n%s", gen)
	}
	for _, name := range lambda.AWSTypeNames() {
		info, _ := lambda.AWSType(name)
		var asIn, asOut bool
		for _, def := range defs {
			asIn = asIn || strings.Contains(def, "input: { aws: "+name+" }")
			asOut = asOut || strings.Contains(def, "output: { aws: "+name+" }")
		}
		if !asIn || !asOut {
			t.Errorf("AWS type %s (%s) not used as both input (%v) and output (%v)", name, info.GoType, asIn, asOut)
		}
	}

	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...")
	mustGo(t, work, []string{"GOOS=linux", "GOARCH=arm64"}, "build", "./...")
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestLambdaBuildIsReproducible runs the generated build program twice, from
// scratch each time, and requires byte-identical zips holding exactly one
// executable `bootstrap` with the fixed timestamp.
func TestLambdaBuildIsReproducible(t *testing.T) {
	t.Parallel()
	work := lambdaModule(t, nil)
	// The commands that rdk apply prints. The build refuses what tidy alone would pick.
	get := []string{"get"}
	for _, r := range (lambda.Kind{}).GoRequires() {
		get = append(get, r.Path+"@"+r.Version)
	}
	mustGo(t, work, nil, get...)
	mustGo(t, work, nil, "mod", "tidy")

	zipPath := filepath.Join(work, ".rdk", "build", "thumbnailer.zip")
	var zips [2][]byte
	for i := range zips {
		if err := os.RemoveAll(filepath.Join(work, ".rdk", "build")); err != nil {
			t.Fatal(err)
		}
		mustGo(t, work, nil, "run", "./rdk-managed/build")
		zips[i] = mustRead(t, zipPath)
	}
	if !bytes.Equal(zips[0], zips[1]) {
		t.Fatalf("two builds of the same source gave different zips (%d and %d bytes)", len(zips[0]), len(zips[1]))
	}

	zr, err := zip.NewReader(bytes.NewReader(zips[0]), int64(len(zips[0])))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 1 {
		t.Fatalf("zip has %d entries, want exactly 1", len(zr.File))
	}
	f := zr.File[0]
	if f.Name != "bootstrap" {
		t.Errorf("zip entry is %q, want bootstrap", f.Name)
	}
	if got := f.Mode().Perm(); got != 0o755 {
		t.Errorf("bootstrap mode = %o, want 755", got)
	}
	if want := time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC); !f.Modified.UTC().Equal(want) {
		t.Errorf("bootstrap modified = %v, want %v", f.Modified.UTC(), want)
	}
}

// TestLambdaBuildRejectsUntidyModule runs the build program before go mod
// tidy: it must refuse, tell the user how to fix go.mod, and write no zip.
func TestLambdaBuildRejectsUntidyModule(t *testing.T) {
	t.Parallel()
	work := lambdaModule(t, nil)
	out, err := goTool(t, work, nil, "run", "./rdk-managed/build")
	if err == nil {
		t.Fatalf("build succeeded on an untidy module; output:\n%s", out)
	}
	for _, want := range []string{"go mod tidy", "go get"} {
		if !strings.Contains(out, want) {
			t.Errorf("output does not mention %q:\n%s", want, out)
		}
	}
	if zips, _ := filepath.Glob(filepath.Join(work, ".rdk", "build", "*.zip")); len(zips) > 0 {
		t.Errorf("zips written despite the failure: %v", zips)
	}
}

// namesRefPattern matches a reference into the names variable.
var namesRefPattern = regexp.MustCompile(`var\.names\["([^"]+)"\]\["([^"]+)"\]`)

// collectNameRefs gathers every var.names["resource"]["input"] in a decoded
// JSON value, as "resource/input".
func collectNameRefs(v any, into map[string]bool) {
	switch x := v.(type) {
	case string:
		for _, m := range namesRefPattern.FindAllStringSubmatch(x, -1) {
			into[m[1]+"/"+m[2]] = true
		}
	case []any:
		for _, e := range x {
			collectNameRefs(e, into)
		}
	case map[string]any:
		for _, e := range x {
			collectNameRefs(e, into)
		}
	}
}

// TestGoldenNamesMatchVariablesFiles checks, for every golden case, that each
// name main.tf.json looks up is in every environment's variables file and that
// the files hold nothing else. terraform plan cannot run offline, and validate
// does not read variable values, so this is what stops a deploy failing on a
// missing key. The want trees are what TestGolden proves apply generates.
func TestGoldenNamesMatchVariablesFiles(t *testing.T) {
	cases, err := os.ReadDir("testdata/golden")
	if err != nil {
		t.Fatal(err)
	}
	checkedFiles := 0
	for _, c := range cases {
		t.Run(c.Name(), func(t *testing.T) {
			tree := readTree(t, filepath.Join("testdata", "golden", c.Name(), "want", "terraform"))
			var main any
			if err := json.Unmarshal([]byte(tree["main.tf.json"]), &main); err != nil {
				t.Fatal(err)
			}
			refs := map[string]bool{}
			collectNameRefs(main, refs)
			for p, content := range tree {
				if !strings.HasPrefix(p, "environments/") || !strings.HasSuffix(p, ".tfvars.json") {
					continue // the .s3.tfbackend files hold no names
				}
				checkedFiles++
				var f struct {
					Names map[string]map[string]string `json:"names"`
				}
				if err := json.Unmarshal([]byte(content), &f); err != nil {
					t.Fatalf("%s: %v", p, err)
				}
				have := map[string]bool{}
				for r, ins := range f.Names {
					for in := range ins {
						have[r+"/"+in] = true
					}
				}
				if diff := cmp.Diff(refs, have); diff != "" {
					t.Errorf("%s: names looked up by main.tf.json (-) and names in the file (+):\n%s", p, diff)
				}
			}
		})
	}
	if checkedFiles == 0 {
		t.Error("no case has a variables file, so nothing was checked")
	}
}

// deploymentValues are the per-deployment values of one deployment file that
// no generated file may hold, except that deployment's own JSON: its account
// numbers, regions, reviewers, ids, repository, and state prefix when it is not
// the default (which the documentation spells).
type deploymentValues struct {
	file   string // the deployment file's path under the case's rdk/deployments
	json   string // the managed path of its JSON
	values []string
}

// loadDeployments reads the deployment files of a case with rdk's own loader.
func loadDeployments(t *testing.T, caseDir string) []deploymentValues {
	t.Helper()
	store, err := repofs.New(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	files, _, err := deployment.Load(store, deployment.DefaultDir)
	if err != nil {
		t.Fatal(err)
	}
	var out []deploymentValues
	for _, f := range files {
		v := []string{f.RepositoryID, f.OwnerID, f.Path.Repository()}
		if f.StatePrefix != deployment.DefaultStatePrefix {
			v = append(v, f.StatePrefix)
		}
		for _, n := range f.Accounts {
			v = append(v, n)
		}
		for _, e := range f.Environments {
			v = append(v, e.Region)
			v = append(v, e.Reviewers...)
		}
		slices.Sort(v)
		out = append(out, deploymentValues{file: f.File, json: apply.ManagedDir + "/deployments/" + f.Path.String() + ".json", values: slices.Compact(v)})
	}
	return out
}

// dataIn is every deployment value of a case, whichever file gives it, and the
// account numbers and regions among them: the values the scan looks for.
func dataIn(t *testing.T, caseDir string) (accounts, regions, others []string) {
	t.Helper()
	acct := regexp.MustCompile(`^\d{12}$`)
	region := regexp.MustCompile(`^[a-z]{2}(-gov)?-[a-z]+-\d$`)
	for _, d := range loadDeployments(t, caseDir) {
		for _, v := range d.values {
			switch {
			case acct.MatchString(v):
				accounts = append(accounts, v)
			case region.MatchString(v):
				regions = append(regions, v)
			default:
				others = append(others, v)
			}
		}
	}
	slices.Sort(accounts)
	slices.Sort(regions)
	slices.Sort(others)
	return slices.Compact(accounts), slices.Compact(regions), slices.Compact(others)
}

// dataStillInTree lists, by path prefix, where generated files still hold
// deployment data. It is empty: after Task 9 only the per-deployment JSON
// (rdk-managed/deployments/**.json, never scanned) holds any. The mechanism
// stays so that a future exception has to be written down, with its reason,
// and the test fails once the exception has gone and its entry has not.
var dataStillInTree = map[string]string{}

// TestGeneratedOutputHoldsNoDeploymentData scans every generated file of a
// golden case, in the managed tree and outside it, for the case's account
// numbers and regions. Only rdk-managed/deployments/**.json may carry them.
func TestGeneratedOutputHoldsNoDeploymentData(t *testing.T) {
	for _, name := range []string{"pipeline", "bootstrap", "environments"} {
		t.Run(name, func(t *testing.T) {
			caseDir := filepath.Join("testdata", "golden", name)
			accounts, regions, others := dataIn(t, caseDir)
			if len(accounts) < 1 || len(regions) < 1 || len(others) < 3 {
				t.Fatalf("the case has too little data to scan for: accounts %v, regions %v, others %v", accounts, regions, others)
			}
			scanFor := slices.Concat(accounts, regions, others)
			work := t.TempDir()
			if err := os.MkdirAll(filepath.Join(work, "rdk"), 0o755); err != nil {
				t.Fatal(err)
			}
			copyDir(t, filepath.Join(caseDir, "rdk"), filepath.Join(work, "rdk"))
			if mod, err := os.ReadFile(filepath.Join(caseDir, "go.mod")); err == nil {
				if err := os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			store, err := repofs.New(work)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := apply.Run(store, "golden"); err != nil {
				t.Fatalf("apply: %v", err)
			}
			files := map[string]string{}
			for rel, c := range readTree(t, filepath.Join(work, apply.ManagedDir)) {
				files[apply.ManagedDir+"/"+rel] = c
			}
			for rel, c := range outsideTree(t, work) {
				files[rel] = c
			}
			for rel, c := range seedTree(t, work) {
				files[rel] = c
			}
			if len(files) < 20 {
				t.Fatalf("only %d generated files: the scan is not looking at the output", len(files))
			}
			found := map[string][]string{}
			for rel, content := range files {
				if strings.HasPrefix(rel, apply.ManagedDir+"/deployments/") && strings.HasSuffix(rel, ".json") {
					continue
				}
				if rel == apply.ManagedDir+"/pipeline/lib.sh" {
					// Where the stack of every by-role zone's roles is (DD-55): nobody chooses it.
					content = strings.ReplaceAll(content, "*) region=us-east-1 ;;", "")
				}
				content = withoutTagsHome(content)
				for _, v := range scanFor {
					if strings.Contains(content, v) || strings.Contains(rel, v) {
						found[rel] = append(found[rel], v)
					}
				}
			}
			covered := map[string]bool{}
			for _, rel := range slices.Sorted(maps.Keys(found)) {
				prefix := ""
				for p := range dataStillInTree {
					if strings.HasPrefix(rel, p) {
						prefix = p
						covered[p] = true
					}
				}
				if prefix == "" {
					t.Errorf("%s holds deployment data %v, and is not in dataStillInTree", rel, found[rel])
				}
			}
			for _, p := range slices.Sorted(maps.Keys(dataStillInTree)) {
				if !covered[p] {
					t.Errorf("dataStillInTree lists %s, but no file under it holds deployment data any more: delete the entry", p)
				}
			}
		})
	}
}

// generateCase applies a golden case's definitions, with the deployment files
// for which keep returns true, and returns every generated file by its
// repository-relative path: the managed tree, the files outside it and the
// seeds.
func generateCase(t *testing.T, caseDir string, keep func(deploymentFile string) bool) map[string]string {
	t.Helper()
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "rdk"), 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, content := range readTree(t, filepath.Join(caseDir, "rdk")) {
		if strings.HasPrefix(rel, "deployments/") && !keep(apply.DefsDir+"/"+rel) {
			continue
		}
		p := filepath.Join(work, "rdk", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	files := map[string]string{}
	for rel, c := range readTree(t, filepath.Join(work, apply.ManagedDir)) {
		files[apply.ManagedDir+"/"+rel] = c
	}
	for rel, c := range outsideTree(t, work) {
		files[rel] = c
	}
	for rel, c := range seedTree(t, work) {
		files[rel] = c
	}
	return files
}

// TestAnotherOwnersDeploymentFileIsInert is the fork scenario: someone else
// has added their own deployment file (other owner, accounts, regions,
// reviewers and state prefix) beside the repository's own. Generating with it
// must change nothing but one new file, that deployment's own JSON, and no
// other generated file may hold any of its values; the repository's own JSON
// must not either. Reading the other file only ever adds its JSON.
func TestAnotherOwnersDeploymentFileIsInert(t *testing.T) {
	caseDir := filepath.Join("testdata", "golden", "pipeline")
	const other = "rdk/deployments/github.com/someone/acme.yaml"
	const otherJSON = "rdk-managed/deployments/github.com/someone/acme.json"
	const ownJSON = "rdk-managed/deployments/github.com/Acme-Org/acme.json"

	without := generateCase(t, caseDir, func(f string) bool { return f != other })
	with := generateCase(t, caseDir, func(string) bool { return true })

	if _, ok := without[otherJSON]; ok {
		t.Fatalf("%s generated without its deployment file", otherJSON)
	}
	if _, ok := with[otherJSON]; !ok {
		t.Fatalf("no %s with its deployment file", otherJSON)
	}
	if len(without) < 20 {
		t.Fatalf("only %d generated files: the comparison is not looking at the output", len(without))
	}
	for p, c := range without {
		if got, ok := with[p]; !ok || got != c {
			t.Errorf("%s changed when another owner's deployment file was added", p)
		}
	}
	for p := range with {
		if _, ok := without[p]; !ok && p != otherJSON {
			t.Errorf("%s appeared when another owner's deployment file was added", p)
		}
	}

	// Its values are in its own JSON, and nowhere else.
	var theirs []string
	for _, d := range loadDeployments(t, caseDir) {
		if d.file == other {
			theirs = d.values
		}
	}
	if len(theirs) < 8 {
		t.Fatalf("too few values to scan for: %v", theirs)
	}
	for _, v := range theirs {
		if !strings.Contains(with[otherJSON], v) {
			t.Errorf("its own JSON lacks %q", v)
		}
	}
	for p, c := range with {
		if p == otherJSON {
			continue
		}
		for _, v := range theirs {
			if strings.Contains(c, v) || strings.Contains(p, v) {
				t.Errorf("%s holds %q, which only %s may", p, v, otherJSON)
			}
		}
	}
	// And the repository's own JSON holds none of the other's.
	if strings.Contains(with[ownJSON], "someone") || strings.Contains(with[ownJSON], "333333333333") {
		t.Errorf("%s holds the other deployment's data:\n%s", ownJSON, with[ownJSON])
	}
}
