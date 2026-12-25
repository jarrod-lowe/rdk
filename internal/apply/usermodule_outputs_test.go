package apply

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const twoOutputs = "outputs:\n  rule_arn: { description: The rule }\n  topic_arn: { description: The topic }\n"

// errorsWith is the diagnostics of a code in a failed run, as "file: summary".
func errorsWith(err error, code string) []string {
	var out []string
	var walk func(error)
	walk = func(err error) {
		var d *diag.Error
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, e := range joined.Unwrap() {
				walk(e)
			}
		} else if errors.As(err, &d) && d.Code == code {
			out = append(out, d.File+": "+d.Summary)
		}
	}
	walk(err)
	return out
}

// Terraform reports a missing output as a cycle or at the generated call, which
// says nothing of the module, so rdk looks for each declared output's block.
func TestRunNamesAnOutputTheModuleLacks(t *testing.T) {
	const rule = "output \"rule_arn\" {\n  value = 1\n}\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string // the outputs named as missing
	}{
		"both there":                 {map[string]string{"main.tf": rule + "output topic_arn { value = 1 }\n"}, nil},
		"in several files, one JSON": {map[string]string{"a.tf": rule, "b.tf.json": `{"output":{"topic_arn":{"value":1}}}`}, nil},
		"a JSON list":                {map[string]string{"b.tf.json": `{"//":"x","output":[{"topic_arn":{"value":1}},{"rule_arn":{"value":1}}]}`}, nil},
		"one missing":                {map[string]string{"main.tf": rule}, []string{"topic_arn"}},
		"none":                       {map[string]string{"main.tf": "locals {}\n"}, []string{"rule_arn", "topic_arn"}},
		"misspelt":                   {map[string]string{"main.tf": rule + "output \"topic-arn\" { value = 1 }\n"}, []string{"topic_arn"}},
		"in a comment and a string":  {map[string]string{"main.tf": rule + "# output \"topic_arn\" {\n/*\noutput \"topic_arn\" {}\n*/\nlocals {\n  x = <<EOT\noutput \"topic_arn\" {}\nEOT\n}\n"}, []string{"topic_arn"}},
		"where Terraform looks not":  {map[string]string{"main.tf": rule, ".hidden.tf": "output \"topic_arn\" {}\n", "sub/main.tf": "output \"topic_arn\" {}\n", "x.tf.bak": "output \"topic_arn\" {}\n"}, []string{"topic_arn"}},
		// Terraform merges an override into a block that exists and refuses it alone.
		"only in overrides": {map[string]string{"main.tf": rule, "override.tf": "output \"topic_arn\" {}\n", "x_override.tf.json": `{"output":{"topic_arn":{}}}`}, []string{"topic_arn"}},
		// The pipeline runs Terraform, which does not read them.
		"OpenTofu's own": {map[string]string{"main.tf": rule, "o.tofu": "output \"topic_arn\" { value = 1 }\n", "o.tofu.json": `{"output":{"topic_arn":{}}}`}, []string{"topic_arn"}},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{}
			for f, text := range tc.files {
				files["terraform/nightly/"+f] = text
			}
			m := rawRepo(t, twoOutputs, files)
			res, err := Run(m, "v")
			got := errorsWith(err, diag.CodeModuleOutputMissing)
			if len(tc.want) == 0 {
				if err != nil || len(warningsOf(res, diag.CodeModuleOutputsUnchecked)) != 0 {
					t.Errorf("err = %v, warnings = %v", err, res.Warnings)
				}
				return
			}
			if len(got) != len(tc.want) {
				t.Fatalf("errors = %q, want one for each of %v (%v)", got, tc.want, err)
			}
			for i, out := range tc.want {
				if !strings.HasPrefix(got[i], "nightly.yaml: ") && !strings.HasPrefix(got[i], "rdk/nightly.yaml: ") || !strings.Contains(got[i], `"`+out+`"`) || !strings.Contains(got[i], "terraform/nightly/") {
					t.Errorf("error = %q, want the definition, the module and %s", got[i], out)
				}
			}
			if _, err := m.ReadFile("rdk-managed/README.md"); err == nil {
				t.Error("something was generated")
			}
		})
	}
}

// rdk says nothing of outputs it could not look for: a module it cannot parse may
// have them, and Terraform reports what is wrong with the file.
func TestRunSaysWhenOutputsWereNotChecked(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"not Terraform": {"terraform/nightly/main.tf": "output \"rule_arn\" {\n"},
		"not JSON":      {"terraform/nightly/main.tf": "", "terraform/nightly/x.tf.json": "{"},
		"a bad label":   {"terraform/nightly/main.tf": "output \"a\" \"b\" {}\n"},
	} {
		res, err := Run(rawRepo(t, twoOutputs, files), "v")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := warningsOf(res, diag.CodeModuleOutputsUnchecked); len(got) != 1 || !strings.HasPrefix(got[0], "terraform/nightly/") {
			t.Errorf("%s: warnings = %v", name, got)
		}
	}
	// Nothing was declared, so there is nothing to look for.
	res, err := Run(rawRepo(t, "", map[string]string{"terraform/nightly/main.tf": "{"}), "v")
	if err != nil || len(warningsOf(res, diag.CodeModuleOutputsUnchecked)) != 0 {
		t.Errorf("err = %v, warnings = %v", err, res.Warnings)
	}
}

// The first apply makes the skeleton, succeeds, and says what to write; the
// second, with nothing written, names it.
func TestANewModuleIsAnnouncedWithWhatItLacks(t *testing.T) {
	m := rawRepo(t, twoOutputs, nil)
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 1 || res.Created[0].Code != diag.CodeModuleCreated || res.Created[0].File != "terraform/nightly/" {
		t.Fatalf("created = %+v", res.Created)
	}
	if text := res.Created[0].Summary + res.Created[0].Hint; !strings.Contains(text, "rule_arn, topic_arn") {
		t.Errorf("it does not say which outputs to write: %s", text)
	}
	_, err = Run(m, "v")
	if got := errorsWith(err, diag.CodeModuleOutputMissing); len(got) != 2 {
		t.Errorf("errors = %v", err)
	}
	m.Files()["terraform/nightly/outputs.tf"] = []byte("output \"rule_arn\" { value = 1 }\noutput \"topic_arn\" { value = 1 }\n")
	if res, err = Run(m, "v"); err != nil || len(res.Created) != 0 {
		t.Errorf("err = %v, created = %+v", err, res.Created)
	}
}

// An empty module in place of a lost one would make the next deployment destroy
// what the lost one made, so rdk makes none. What it generated before is how it
// knows.
func TestALostModuleIsNotReplacedByASkeleton(t *testing.T) {
	m := rawRepo(t, "", nil)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	before, _ := m.ReadFile("rdk-managed/terraform/main.tf.json")
	for p := range moduleFiles(m) {
		delete(m.Files(), p)
	}
	_, err := Run(m, "v")
	wantCodes(t, err, diag.CodeModuleDirMissing)
	if len(moduleFiles(m)) != 0 {
		t.Error("a skeleton was made")
	}
	if after, _ := m.ReadFile("rdk-managed/terraform/main.tf.json"); string(after) != string(before) {
		t.Error("the generated Terraform changed")
	}
	// The way to start again, which the hint gives.
	var d *diag.Error
	if !errors.As(err, &d) || d.File != "terraform/nightly/" || !strings.Contains(d.Hint, "rdk-managed/terraform/main.tf.json") || !strings.Contains(d.Hint, "commit") {
		t.Fatalf("error = %+v", d)
	}
	delete(m.Files(), "rdk-managed/terraform/main.tf.json")
	if res, err := Run(m, "v"); err != nil || len(res.Created) != 1 {
		t.Errorf("err = %v, created = %+v", err, res.Created)
	}
}

// What was generated before is evidence only when it can be read and calls this
// module: a broken or unrelated file must not stop a new definition.
func TestANewModuleIsNotTakenForALostOne(t *testing.T) {
	for name, text := range map[string]string{
		"no modules":     `{"terraform":{}}`,
		"another module": `{"module":{"other":{"source":"../../terraform/other"}}}`,
		"not a raw one":  `{"module":{"nightly":{"source":"./modules/lambda"}}}`,
		"an empty file":  "{}",
	} {
		if res, err := Run(rawRepo(t, "", map[string]string{"rdk-managed/terraform/main.tf.json": text}), "v"); err != nil || len(res.Created) != 1 {
			t.Errorf("%s: err = %v, created = %+v", name, err, res.Created)
		}
	}
}

// Where case does not count, terraform/Nightly is the module here and is not in
// the pipeline.
func TestRunRefusesADirectoryThatDiffersInCase(t *testing.T) {
	for dir, want := range map[string]string{"terraform/Nightly": "terraform/Nightly", "Terraform/nightly": "Terraform"} {
		_, err := Run(rawRepo(t, "", map[string]string{dir + "/main.tf": ""}), "v")
		wantCodes(t, err, diag.CodeModuleDirUnusable)
		var d *diag.Error
		if errors.As(err, &d); d.File != want || !strings.Contains(d.Summary, "case") || !strings.Contains(d.Hint, "or to something else") {
			t.Errorf("%s: %+v", dir, d.Diagnostic)
		}
	}
	// The right one beside it is not ambiguous.
	if _, err := Run(rawRepo(t, "", map[string]string{"terraform/Nightly/main.tf": "", "terraform/nightly/main.tf": ""}), "v"); err != nil {
		t.Error(err)
	}
}

func TestAModuleFileThatCannotBeReadIsNotCheckedAndSaysSo(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{"config.yaml": "kind: config\nname: demo\n", "nightly.yaml": rawText + twoOutputs} {
		if err := errors.Join(os.MkdirAll(filepath.Join(root, "rdk"), 0o755), os.WriteFile(filepath.Join(root, "rdk", name), []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "terraform", "nightly")
	if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, "main.tf"), nil, 0o644), os.Symlink("/nowhere.tf", filepath.Join(dir, "x.tf"))); err != nil {
		t.Fatal(err)
	}
	store, err := repofs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(store, "v")
	if err != nil {
		t.Fatal(err)
	}
	if got := warningsOf(res, diag.CodeModuleOutputsUnchecked); !slices.Equal(got, []string{"terraform/nightly/x.tf"}) {
		t.Errorf("warnings = %v", got)
	}
}

// If what the last apply generated cannot be read, a missing directory may be new
// or lost, and only the user knows. When none is missing there is no question, and
// the apply writes the file again: that is how a conflict in it is resolved.
func TestAnUnreadableLastApplyStopsOnlyANewSkeleton(t *testing.T) {
	const conflict = "<<<<<<< HEAD\n{\"module\":{}}\n=======\n{}\n>>>>>>> other\n"
	for name, text := range map[string]string{"a conflict": conflict, "empty": "", "cut short": "{", "another shape": `{"module":[1]}`} {
		m := rawRepo(t, "", map[string]string{publishedRoot: text})
		_, err := Run(m, "v")
		wantCodes(t, err, diag.CodeModuleDirMissing)
		var d *diag.Error
		if errors.As(err, &d); !strings.Contains(d.Summary, publishedRoot) || !strings.Contains(d.Hint, "git checkout --ours "+publishedRoot) || strings.Contains(d.Hint, "delete") {
			t.Errorf("%s: %+v", name, d.Diagnostic)
		}
		if len(moduleFiles(m)) != 0 {
			t.Errorf("%s: a skeleton was made", name)
		}

		m.Files()["terraform/nightly/main.tf"] = []byte("locals {}\n")
		if _, err := Run(m, "v"); err != nil {
			t.Errorf("%s, with nothing missing: %v", name, err)
		}
		if got, _ := m.ReadFile(publishedRoot); !strings.Contains(string(got), "../../terraform/nightly") {
			t.Errorf("%s: the file was not written again: %s", name, got)
		}
	}
	// It cannot be opened at all.
	m := rawRepo(t, "", nil)
	_, err := Run(readFileErrStore{m, publishedRoot}, "v")
	wantCodes(t, err, diag.CodeModuleDirMissing)
}

type readFileErrStore struct {
	repofs.Store
	path string
}

func (s readFileErrStore) ReadFile(p string) ([]byte, error) {
	if p == s.path {
		return nil, errors.New("permission denied")
	}
	return s.Store.ReadFile(p)
}

// Deleting the file would give a lost module an empty skeleton as well as a new
// one. When it can be read again, rdk tells the two apart.
func TestResolvingTheConflictTellsALostModuleFromANewOne(t *testing.T) {
	m := rawRepo(t, "", nil)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	ours, _ := m.ReadFile(publishedRoot)
	for p := range moduleFiles(m) {
		delete(m.Files(), p)
	}
	m.Files()["rdk/fresh.yaml"] = []byte(strings.Replace(rawText, "nightly", "fresh", 1))
	missing := func(err error, name string) bool {
		return err != nil && strings.Contains(err.Error(), "terraform/"+name+"/")
	}
	m.Files()[publishedRoot] = []byte("<<<<<<< HEAD\n")
	if _, err := Run(m, "v"); !missing(err, "nightly") || !missing(err, "fresh") {
		t.Errorf("with a conflict: %v", err)
	}
	m.Files()[publishedRoot] = ours
	if _, err := Run(m, "v"); !missing(err, "nightly") || missing(err, "fresh") {
		t.Errorf("without one: %v", err)
	}
	m.Files()["terraform/nightly/main.tf"] = []byte("locals {}\n")
	if res, err := Run(m, "v"); err != nil || len(res.Created) != 1 || res.Created[0].File != "terraform/fresh/" {
		t.Errorf("with the lost one back: %v, %+v", err, res.Created)
	}
}

// An emptied directory was a module if the last apply called it. Removing it to
// have a skeleton would then only lead to the next error.
func TestAnEmptiedModuleIsNotSentToTheNextError(t *testing.T) {
	for name, tc := range map[string]struct {
		published string
		want      string
		wantNot   string
	}{
		"called before":  {`{"module":{"nightly":{"source":"../../terraform/nightly"}}}`, "git restore terraform/nightly", "remove the directory and re-run"},
		"cannot be told": {"<<<<<<<", "git restore terraform/nightly", "remove the directory and re-run"},
		"never called":   {`{"module":{}}`, "remove the directory and re-run", "git restore"},
	} {
		_, err := Run(rawRepo(t, "", map[string]string{publishedRoot: tc.published, "terraform/nightly/README.md": ""}), "v")
		wantCodes(t, err, diag.CodeModuleDirUnusable)
		var d *diag.Error
		if errors.As(err, &d); !strings.Contains(d.Hint, tc.want) || strings.Contains(d.Hint, tc.wantNot) {
			t.Errorf("%s: hint = %s", name, d.Hint)
		}
	}
}
