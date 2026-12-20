package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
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

// seedTree returns the files apply seeded into the work directory: everything
// outside the definitions, rdk's own directories and the go.mod fixture.
func seedTree(t *testing.T, work string) map[string]string {
	t.Helper()
	seeds := map[string]string{}
	for rel, content := range readTree(t, work) {
		top, _, _ := strings.Cut(rel, "/")
		if top == apply.DefsDir || top == apply.ManagedDir || top == ".rdk" || rel == "go.mod" {
			continue
		}
		seeds[rel] = content
	}
	return seeds
}

// writeTree replaces dir with the given files; it removes dir when there are none.
func writeTree(t *testing.T, dir string, tree map[string]string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	for rel, content := range tree {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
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
			copyDir(t, filepath.Join(caseDir, "rdk"), filepath.Join(work, "rdk"))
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

			gotSeeds := seedTree(t, work)

			wantDir := filepath.Join(caseDir, "want")
			wantSeedsDir := filepath.Join(caseDir, "want-seeds")
			if *update {
				writeTree(t, wantDir, got)
				writeTree(t, wantSeedsDir, gotSeeds)
				t.Logf("updated %s and %s", wantDir, wantSeedsDir)
				return
			}
			want := readTree(t, wantDir)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("generated tree differs from golden (-want +got):\n%s\n(review the change, then: go test -run TestGolden -update)", diff)
			}
			// No want-seeds directory means the case promises to seed nothing.
			wantSeeds := map[string]string{}
			if _, err := os.Stat(wantSeedsDir); err == nil {
				wantSeeds = readTree(t, wantSeedsDir)
			}
			if diff := cmp.Diff(wantSeeds, gotSeeds); diff != "" {
				t.Errorf("seeded files differ from golden (-want +got):\n%s\n(review the change, then: go test -run TestGolden -update)", diff)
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

// TestTerraformValidate is a local smoke test; skipped when terraform (or
// tofu) isn't installed. It needs network for provider download, so it is
// not part of the deterministic core suite. It runs over every golden case
// that produces Terraform modules.
func TestTerraformValidate(t *testing.T) {
	tf, err := exec.LookPath("tofu")
	if err != nil {
		tf, err = exec.LookPath("terraform")
	}
	if err != nil {
		t.Fatal("neither tofu nor terraform is installed; rdk's suite validates generated Terraform and must not pass without it — install OpenTofu or Terraform")
	}
	cases, err := os.ReadDir("testdata/golden")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name(), func(t *testing.T) {
			work := t.TempDir()
			os.MkdirAll(filepath.Join(work, "rdk"), 0o755)
			copyDir(t, filepath.Join("testdata", "golden", c.Name(), "rdk"), filepath.Join(work, "rdk"))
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
			// Finding (terraform 1.x, checked by hand): validate does not need
			// the zip. filebase64sha256(var.zip_path) is not evaluated at
			// validate time, so no placeholder is written; plan and apply do
			// need the real zip, which the build step provides.
			for _, args := range [][]string{{"init", "-backend=false"}, {"validate"}} {
				cmd := exec.Command(tf, args...)
				cmd.Dir = tfDir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s %v: %v\n%s", tf, args, err, out)
				}
			}
		})
	}
}
