package audit

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

const golden = "../../testdata/golden"

// project is the files of one of the golden projects, without what rdk makes of them.
func project(t *testing.T, name string) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := filepath.Join(golden, name)
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if e.IsDir() {
			if slices.Contains([]string{"want", "want-outside", "want-seeds"}, rel) {
				return fs.SkipDir
			}
			return nil
		}
		raw, err := os.ReadFile(p)
		files[filepath.ToSlash(rel)] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func store(files map[string]string) (*repofs.Mem, Files) {
	m := repofs.NewMem()
	var names []string
	for name, body := range files {
		m.Files()[name] = []byte(body)
		names = append(names, name)
	}
	slices.Sort(names)
	return m, func() ([]string, error) { return names, nil }
}

// Every golden project can be reported on, and comes out the same each time.
func TestEveryGoldenProject(t *testing.T) {
	entries, err := os.ReadDir(golden)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Run(e.Name(), func(t *testing.T) {
			files := project(t, e.Name())
			var first []byte
			for range 3 {
				s, list := store(files)
				r, _, err := Make(s, "v1.0.0", list)
				if err != nil {
					t.Fatal(err)
				}
				out, err := r.JSON()
				if err != nil {
					t.Fatal(err)
				}
				if first == nil {
					if bytes.Contains(out, []byte(`"AWS":`)) {
						t.Error("a value has the form that rdk keeps it in, and not the author's")
					}
					for _, d := range r.Definitions {
						for _, s := range d.Settings {
							if s.Value == nil && s.From != nil && s.Unused == "" {
								t.Errorf("%s has %s, and the report does not say what it is", *s.From, s.Setting)
							}
						}
					}
					first = out
					t.Logf("%d bytes, %d bypasses", len(out), len(r.Bypasses))
				}
				if !bytes.Equal(first, out) {
					t.Fatal("the same files make another report")
				}
				if dir := os.Getenv("AUDIT_DUMP"); dir != "" {
					_ = os.WriteFile(filepath.Join(dir, e.Name()+".json"), out, 0o644)
					_ = os.WriteFile(filepath.Join(dir, e.Name()+".txt"), []byte(r.Text()), 0o644)
				}
			}
		})
	}
}
