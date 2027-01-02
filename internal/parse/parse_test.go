package parse

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// memWith seeds an in-memory store with definition files under rdk/.
func memWith(t *testing.T, files map[string]string) repofs.Store {
	t.Helper()
	m := repofs.NewMem()
	for name, body := range files {
		if err := m.Seed("rdk/"+name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

const goodConfig = "kind: config\nname: demo\n"
const goodBucket = "kind: s3-bucket\nname: assets\ndescription: Static assets\n"

func errContains(t *testing.T, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("want error, got nil")
	}
	for _, w := range wants {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not contain %q", err.Error(), w)
		}
	}
}

func TestParseValid(t *testing.T) {
	defs, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "assets.yaml": goodBucket}), "rdk")
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
	if len(defs) != 2 {
		t.Fatalf("got %d definitions, want 2", len(defs))
	}
	// ReadDir returns sorted names: assets.yaml before config.yaml.
	if defs[0].Kind != "s3-bucket" || defs[0].Name != "assets" {
		t.Errorf("defs[0] = %s/%s, want s3-bucket/assets", defs[0].Kind, defs[0].Name)
	}
	if defs[0].Attrs["description"] != "Static assets" {
		t.Errorf("description attr = %v", defs[0].Attrs["description"])
	}
}

func TestUnknownKind(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: volcano\nname: x\n"}), "rdk")
	errContains(t, err, "x.yaml", "volcano", "unknown kind")
}

// Naming the alternatives turns a dead end into a next step; the registry
// already knows them, so there is no reason to make the author go looking.
func TestUnknownKindListsKnownKinds(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: volcano\nname: x\n"}), "rdk")
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	for _, want := range []string{"known kinds", "config", "s3-bucket"} {
		if !strings.Contains(d.Hint, want) {
			t.Errorf("hint %q does not mention %q", d.Hint, want)
		}
	}
}

func TestTheFirstPartOfAKindSuggestsTheWholeNames(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "sizes.yaml": "kind: policy\nname: sizes\ndescription: d\nsizes: {}\n"}), "rdk")
	errContains(t, err, "sizes.yaml", `unknown kind "policy"; did you mean `, `"policy/lambda"`)
}

// A near-miss is the common case for an unknown kind, so say the likely fix.
func TestUnknownKindSuggestsNearMatch(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: s3-buckets\nname: x\ndescription: d\n"}), "rdk")
	errContains(t, err, "did you mean", "s3-bucket")
}

func TestUnknownField(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: s3-bucket\nname: x\ndescription: d\ncolour: red\n"}), "rdk")
	errContains(t, err, "x.yaml", "colour", "unknown field")
}

func TestUnknownFieldListsValidFields(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: s3-bucket\nname: x\ndescription: d\ncolour: red\n"}), "rdk")
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	for _, want := range []string{"valid fields", "name", "description"} {
		if !strings.Contains(d.Hint, want) {
			t.Errorf("hint %q does not mention %q", d.Hint, want)
		}
	}
}

// Two unknown fields must always produce the same error, or a diagnostic is
// not reproducible and anything automating against it is flaky.
func TestUnknownFieldErrorIsDeterministic(t *testing.T) {
	body := "kind: s3-bucket\nname: x\ndescription: d\nalpha: 1\nomega: 2\n"
	first := ""
	for i := 0; i < 20; i++ {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": body}), "rdk")
		var d *diag.Error
		if !errors.As(err, &d) {
			t.Fatalf("want a diagnostic, got %v", err)
		}
		if first == "" {
			first = d.Field
		}
		if d.Field != first {
			t.Fatalf("run %d reported field %q, run 0 reported %q", i, d.Field, first)
		}
	}
	if first != "alpha" {
		t.Errorf("reported field %q, want the first in sorted order, %q", first, "alpha")
	}
}

func TestUnknownFieldSuggestsNearMatch(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: s3-bucket\nname: x\ndescriptoin: d\n"}), "rdk")
	errContains(t, err, "descriptoin", "did you mean", "description")
}

// The library rejects duplicate keys by default; pin it, because the default is
// one AllowDuplicateMapKey() away from flipping on a dependency bump.
func TestDuplicateFieldRejected(t *testing.T) {
	dup := "kind: s3-bucket\nname: assets\ndescription: First\ndescription: Second\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": dup}), "rdk")
	errContains(t, err, "x.yaml", "description", "already defined")
}

// "missing 'kind'" is the wrong diagnosis when kind is present but not a string.
func TestKindMustBeAString(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: 3\nname: x\n"}), "rdk")
	errContains(t, err, "x.yaml", "kind", "must be a string", "number")
}

func TestEmptyFileRejected(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": ""}), "rdk")
	errContains(t, err, "x.yaml", "empty")
}

// Go's type names are an implementation detail; an author writing YAML should be
// told the YAML type they wrote.
func TestWrongTypeNamesYAMLType(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: s3-bucket\nname: x\ndescription: 123\n"}), "rdk")
	errContains(t, err, "x.yaml", "description", "must be a string", "number")
	if strings.Contains(err.Error(), "uint64") {
		t.Errorf("error leaks a Go type name: %q", err.Error())
	}
}

// A definition in a .yml file was silently ignored: a valid resource, dropped,
// exit 0. Extension typos fail loudly like any other malformed definition.
func TestYmlExtensionRejected(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "assets.yml": goodBucket}), "rdk")
	errContains(t, err, "assets.yml", ".yaml")
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	if !strings.Contains(d.Hint, "assets.yaml") {
		t.Errorf("hint %q does not name the corrected filename", d.Hint)
	}
}

// rdk/ holds definitions and nothing else: a file rdk cannot process is a
// mistake to surface, not clutter to step around.
func TestUnprocessableFileRejected(t *testing.T) {
	for _, name := range []string{"README.md", "notes.txt", "deploy.sh"} {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, name: "whatever\n"}), "rdk")
		errContains(t, err, name, "cannot process")
	}
}

// Nesting is not part of the definitions model, and a directory full of
// definitions would otherwise be skipped in full.
func TestDirectoryRejected(t *testing.T) {
	m := repofs.NewMem()
	if err := m.Seed("rdk/config.yaml", []byte(goodConfig)); err != nil {
		t.Fatal(err)
	}
	if err := m.Seed("rdk/buckets/assets.yaml", []byte(goodBucket)); err != nil {
		t.Fatal(err)
	}
	_, _, err := Dir(m, "rdk")
	errContains(t, err, "buckets", "directories")
}

// Setting a definition aside is deliberate, so it is allowed — but it changes
// what rdk generates, so it is never silent.
func TestSetAsideFilesWarn(t *testing.T) {
	for _, name := range []string{"logs.yaml.disabled", "bucket.yaml.example"} {
		defs, warnings, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "assets.yaml": goodBucket, name: goodBucket}), "rdk")
		if err != nil {
			t.Fatalf("%s: Dir: %v", name, err)
		}
		if len(defs) != 2 {
			t.Errorf("%s: got %d definitions, want 2", name, len(defs))
		}
		if len(warnings) != 1 {
			t.Fatalf("%s: got %d warnings, want 1", name, len(warnings))
		}
		if warnings[0].File != name {
			t.Errorf("%s: warning names file %q", name, warnings[0].File)
		}
		if warnings[0].Code != diag.CodeSetAside {
			t.Errorf("%s: code = %q, want %q", name, warnings[0].Code, diag.CodeSetAside)
		}
		if !strings.Contains(warnings[0].Summary, filepath.Ext(name)) {
			t.Errorf("%s: summary %q does not name the suffix that matched", name, warnings[0].Summary)
		}
	}
}

// A stale .orig may hold work someone still wants; say it is there.
func TestEditorArtifactsWarn(t *testing.T) {
	cases := []struct{ name, suffix string }{
		{"assets.yaml.orig", ".orig"},
		{"assets.yaml.rej", ".rej"},
		{"assets.yaml.bak", ".bak"},
		{"assets.yaml~", "~"},
	}
	for _, c := range cases {
		_, warnings, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, c.name: goodBucket}), "rdk")
		if err != nil {
			t.Fatalf("%s: Dir: %v", c.name, err)
		}
		if len(warnings) != 1 {
			t.Fatalf("%s: got %d warnings, want 1", c.name, len(warnings))
		}
		if warnings[0].File != c.name {
			t.Errorf("%s: warning names file %q", c.name, warnings[0].File)
		}
		if warnings[0].Code != diag.CodeEditorArtifact {
			t.Errorf("%s: code = %q, want %q", c.name, warnings[0].Code, diag.CodeEditorArtifact)
		}
		if !strings.Contains(warnings[0].Summary, c.suffix) {
			t.Errorf("%s: summary %q does not name the suffix that matched", c.name, warnings[0].Summary)
		}
	}
}

// rdk/ holds definitions; anything else in it gets one line of output. These
// files are exempt from being errors because nobody chooses to create them,
// but not from being mentioned (rule 6).
func TestMachineMadeFilesWarn(t *testing.T) {
	for _, name := range []string{".DS_Store", ".gitignore", ".gitkeep", ".assets.yaml.swp", "Thumbs.db"} {
		defs, warnings, err := Dir(memWith(t, map[string]string{
			"config.yaml": goodConfig, "assets.yaml": goodBucket, name: "x",
		}), "rdk")
		if err != nil {
			t.Fatalf("%s: Dir: %v", name, err)
		}
		if len(defs) != 2 {
			t.Errorf("%s: got %d definitions, want 2", name, len(defs))
		}
		if len(warnings) != 1 {
			t.Fatalf("%s: got %d warnings, want 1", name, len(warnings))
		}
		if warnings[0].Code != diag.CodeMachineFile {
			t.Errorf("%s: code = %q, want %q", name, warnings[0].Code, diag.CodeMachineFile)
		}
		if warnings[0].File != name {
			t.Errorf("%s: warning names file %q", name, warnings[0].File)
		}
	}
}

// A leading dot must not change the verdict on an identical mistake: a hidden
// definition with the wrong extension was silently dropped, exit 0.
func TestHiddenFilesGetTheSameVerdictAsVisibleOnes(t *testing.T) {
	for _, name := range []string{".assets.yml", ".notes.txt", ".deploy.sh"} {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, name: "x"}), "rdk")
		var d *diag.Error
		if !errors.As(err, &d) {
			t.Fatalf("%s: want a diagnostic, got %v", name, err)
		}
		if d.File != name {
			t.Errorf("%s: error names file %q", name, d.File)
		}
	}
}

// Warnings are output; DD-1 applies to them as much as to generated files.
func TestWarningsAreSorted(t *testing.T) {
	files := map[string]string{"config.yaml": goodConfig, "assets.yaml": goodBucket,
		"c.yaml.disabled": goodBucket, "a.yaml.disabled": goodBucket, "b.yaml.example": goodBucket}
	_, warnings, err := Dir(memWith(t, files), "rdk")
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
	names := make([]string, len(warnings))
	for i, w := range warnings {
		names[i] = w.File
	}
	want := []string{"a.yaml.disabled", "b.yaml.example", "c.yaml.disabled"}
	if len(names) != len(want) {
		t.Fatalf("got %d warnings, want %d: %v", len(names), len(want), names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("warnings[%d] = %q, want %q", i, names[i], want[i])
		}
	}
}

func TestMissingRequiredField(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: s3-bucket\nname: x\n"}), "rdk")
	errContains(t, err, "x.yaml", "description", "required", "What this bucket is for")
}

func TestDuplicateName(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "a.yaml": goodBucket, "b.yaml": goodBucket}), "rdk")
	errContains(t, err, "duplicate", "assets")
}

func TestExactlyOneConfig(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"a.yaml": goodBucket}), "rdk")
	errContains(t, err, "config")
}

// A multi-document file is a natural thing to write coming from Kubernetes, and
// decoding silently kept only the first document — a partial apply with no error.
func TestMultiDocumentRejected(t *testing.T) {
	multi := goodBucket + "---\nkind: s3-bucket\nname: logs\ndescription: Log storage\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "multi.yaml": multi}), "rdk")
	errContains(t, err, "multi.yaml", "---")
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	if !strings.Contains(d.Hint, "one definition per file") {
		t.Errorf("hint %q does not explain the fix", d.Hint)
	}
}

// A leading separator is ordinary YAML style for a single document, not a second one.
func TestLeadingDocumentSeparatorAccepted(t *testing.T) {
	defs, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "assets.yaml": "---\n" + goodBucket}), "rdk")
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
	if len(defs) != 2 {
		t.Fatalf("got %d definitions, want 2", len(defs))
	}
	if defs[0].Name != "assets" {
		t.Errorf("defs[0].Name = %q, want assets", defs[0].Name)
	}
}

// A trailing separator ends the document; there is no second definition to lose.
func TestTrailingDocumentSeparatorAccepted(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "assets.yaml": goodBucket + "---\n"}), "rdk")
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
}

// name is IdentifierType now (see TestIdentifierField* below), so the
// generic required-string-empty case is exercised on description instead.
func TestEmptyRequiredFieldRejected(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: s3-bucket\nname: x\ndescription: \"\"\n"}), "rdk")
	errContains(t, err, "x.yaml", "description", "empty")
}

// A name that cannot be a Terraform identifier is an invalid definition: it
// reaches generated Terraform as the module block's label, not as a value, so
// a dot, a leading digit, or a space would produce HCL that fails to parse
// far from here.
func TestIdentifierFieldRejectsIllegalForms(t *testing.T) {
	cases := []struct{ label, value string }{
		{"dot", "logs.example"},
		{"leading digit", "123-assets"},
		{"space", "my assets"},
		{"empty after trim", "   "},
		{"leading dash", "-assets"},
		// A leading Unicode decimal digit (Arabic-Indic 1) is rejected exactly
		// like a leading ASCII digit — confirmed against `terraform validate`.
		{"leading non-ASCII digit", "۱assets"},
		// Emoji are not Unicode letters (\p{L}) or decimal digits (\p{Nd}), so
		// they stay rejected under the widened pattern — confirmed against
		// `terraform validate`.
		{"emoji", "assets🎉"},
	}
	for _, c := range cases {
		body := fmt.Sprintf("kind: s3-bucket\nname: %q\ndescription: d\n", c.value)
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": body}), "rdk")
		var d *diag.Error
		if !errors.As(err, &d) {
			t.Fatalf("%s: error is not a diagnostic: %v", c.label, err)
		}
		if d.Code != diag.CodeFieldNotIdentifier {
			t.Errorf("%s: code = %q, want %q", c.label, d.Code, diag.CodeFieldNotIdentifier)
		}
		if d.Field != "name" {
			t.Errorf("%s: field = %q, want %q", c.label, d.Field, "name")
		}
		if !strings.Contains(d.Error(), c.value) {
			t.Errorf("%s: error %q does not name the offending value %q", c.label, d.Error(), c.value)
		}
	}
}

// Resource names are lowercase ASCII letters, digits and dashes, starting
// with a letter and not ending with a dash. Names feed S3 bucket names, IAM
// role names, DNS labels, environment-variable keys and Go packages, and many
// of those accept nothing wider; one strict rule also stops near-duplicates
// (photo-store and photo_store, Photos and photos) from colliding downstream.
func TestIdentifierFieldAcceptsLegalForms(t *testing.T) {
	for _, n := range []string{
		"assets", "web-server", "a1", "a", "x-1-y", "a--b",
	} {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: s3-bucket\nname: " + n + "\ndescription: d\n"}), "rdk")
		if err != nil {
			t.Errorf("%s: Dir: %v", n, err)
		}
	}
}

func TestIdentifierFieldRejectsAnythingOutsideTheNameRule(t *testing.T) {
	for _, n := range []string{
		"café", "naïve", "日本語", "a۱", // not ASCII
		"Assets", "webServer", // upper case
		"_private", "_", "under_score", // underscores
		"trailing-dash-", "-lead", "1abc", "a.b", "a b",
	} {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": "kind: s3-bucket\nname: \"" + n + "\"\ndescription: d\n"}), "rdk")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != diag.CodeFieldNotIdentifier {
			t.Errorf("%q: err = %v, want %s", n, err, diag.CodeFieldNotIdentifier)
			continue
		}
		if !strings.Contains(d.Hint, "lowercase") {
			t.Errorf("%q: hint %q does not state the rule", n, d.Hint)
		}
	}
}

// The code is the part a machine can match on, so it has to be set at the
// point of failure, not reconstructed later.
func TestErrorsCarryTheirCode(t *testing.T) {
	cases := []struct {
		file, body, code string
	}{
		{"x.yaml", "kind: volcano\nname: x\n", diag.CodeUnknownKind},
		{"x.yaml", "kind: s3-bucket\nname: x\ndescription: d\ncolour: red\n", diag.CodeUnknownField},
		{"x.yaml", "", diag.CodeEmptyFile},
		{"notes.txt", "scratch\n", diag.CodeUnprocessableFile},
		{"assets.yml", goodBucket, diag.CodeWrongExtension},
	}
	for _, c := range cases {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, c.file: c.body}), "rdk")
		var d *diag.Error
		if !errors.As(err, &d) {
			t.Fatalf("%s: error is not a diagnostic: %v", c.file, err)
		}
		if d.Code != c.code {
			t.Errorf("%s: code = %q, want %q", c.file, d.Code, c.code)
		}
		if d.File != c.file {
			t.Errorf("%s: file = %q", c.file, d.File)
		}
	}
}

// DD-12: a definition names values, it never computes them. Terraform reads
// "${" and "%{" inside any JSON string argument as template syntax, and JSON
// encoding does not escape them, so a string field carrying either would be
// evaluated rather than passed through: an undefined reference fails
// `terraform validate` far from here, and a defined one silently changes the
// value. Rejected at parse time, against the field that carries it.
func TestStringFieldRejectsTerraformTemplateSyntax(t *testing.T) {
	cases := []struct{ label, file, kind, field, value string }{
		{"interpolation", "x.yaml", "s3-bucket", "description", "Assets for ${project}"},
		{"directive", "x.yaml", "s3-bucket", "description", "%{ if prod }live%{ endif }"},
		// Terraform's own escape is still Terraform syntax in a definition:
		// accepting it would make authors learn the target's quoting rules.
		{"escaped interpolation", "x.yaml", "s3-bucket", "description", "costs $${x}"},
	}
	for _, c := range cases {
		files := map[string]string{"config.yaml": goodConfig}
		files[c.file] = fmt.Sprintf("kind: %s\nname: assets\n%s: %q\n", c.kind, c.field, c.value)
		_, _, err := Dir(memWith(t, files), "rdk")
		var d *diag.Error
		if !errors.As(err, &d) {
			t.Fatalf("%s: want a diagnostic, got %v", c.label, err)
		}
		if d.Code != diag.CodeTemplateSyntax {
			t.Errorf("%s: code = %q, want %q", c.label, d.Code, diag.CodeTemplateSyntax)
		}
		if d.File != c.file || d.Field != c.field {
			t.Errorf("%s: located at %s/%s, want %s/%s", c.label, d.File, d.Field, c.file, c.field)
		}
		if !strings.Contains(d.Error(), c.value) {
			t.Errorf("%s: error %q does not name the offending value %q", c.label, d.Error(), c.value)
		}
	}
}

// The check is for Terraform's two template introducers only; a dollar sign,
// a percent sign or a brace on its own is ordinary text.
func TestStringFieldAcceptsDollarsPercentsAndBraces(t *testing.T) {
	for _, v := range []string{"costs $5", "100% static", "{json}", "$ {spaced}", "% {spaced}", "trailing $", "trailing %"} {
		body := fmt.Sprintf("kind: s3-bucket\nname: assets\ndescription: %q\n", v)
		if _, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": body}), "rdk"); err != nil {
			t.Errorf("%q: Dir: %v", v, err)
		}
	}
}

func intp(i int) *int { return &i }

var fakeFields = []schema.Field{
	{Name: "name", Type: schema.StringType, Required: true, Description: "n", Example: "x"},
	{Name: "memory_mb", Type: schema.IntType, Description: "memory", Example: "256", Min: intp(128), Max: intp(10240)},
	{Name: "count", Type: schema.IntType, Description: "unbounded count", Example: "3"},
	{Name: "input", Type: schema.TypeRefType, Description: "input type", Example: "{ aws: S3Event }", Choices: []string{"S3Event", "SQSEvent"}},
}

// validateFake decodes body with the real YAML decoder, so the values have the
// types goccy really produces, and validates it against a schema literal. The
// registry is never involved.
func validateFake(t *testing.T, fields []schema.Field, body string) (map[string]any, error) {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal([]byte("kind: fake\nname: f\n"+body), &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "kind") // as parseFile does
	return validateFields("f.yaml", "fake", schema.Kind{Name: "fake", Fields: fields}, doc)
}

func parseFake(t *testing.T, body string) (Definition, error) {
	t.Helper()
	attrs, err := validateFake(t, fakeFields, body)
	return Definition{Kind: "fake", Name: "f", File: "f.yaml", Attrs: attrs}, err
}

func TestIntFieldParsesToInt(t *testing.T) {
	for _, body := range []string{"memory_mb: 256\n", "memory_mb: 256.0\n"} {
		d, err := parseFake(t, body)
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		v, ok := d.Attrs["memory_mb"].(int)
		if !ok || v != 256 {
			t.Errorf("%q: attr = %#v, want int 256", body, d.Attrs["memory_mb"])
		}
	}
}

// A number can have words beside it, such as never. They stay text.
func TestIntFieldTakesItsWords(t *testing.T) {
	days := schema.Field{Name: "days", Type: schema.IntType, Description: "d", Example: "7", Min: intp(1), Max: intp(99), Words: []string{"never"}}
	byType := schema.Field{Name: "by_type", Type: schema.MapType, Description: "d", Example: "e", Item: &days}
	attrs, err := validateFake(t, []schema.Field{days, byType, fakeFields[0]}, "days: never\nby_type: { dev: 7, prod: never }\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"dev": 7, "prod": "never"}; attrs["days"] != "never" || !reflect.DeepEqual(attrs["by_type"], want) {
		t.Errorf("%v", attrs)
	}
	for body, want := range map[string]string{
		"days: Never\n": `field "days" must be a whole number or never, got string "Never"`,
		"days: 0\n":     `field "days" is 0, outside the allowed range 1 to 99 or never`,
		"days: \"7\"\n": `field "days" must be a whole number or never, got string "7"`,
	} {
		_, err := validateFake(t, []schema.Field{days, fakeFields[0]}, body)
		var d *diag.Error
		if !errors.As(err, &d) || d.Summary != want {
			t.Errorf("%q: %v", body, err)
		}
	}
	if _, err := parseFake(t, "memory_mb: never\n"); err == nil {
		t.Error("a number without words takes one")
	}
}

func TestIntFieldAbsentIsNotInAttrs(t *testing.T) {
	d, err := parseFake(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, present := d.Attrs["memory_mb"]; present {
		t.Error("absent optional int was added to attrs")
	}
}

func TestFieldValueErrors(t *testing.T) {
	cases := []struct {
		label, body, code, field string
		wants                    []string
	}{
		{"string int", "memory_mb: \"256\"\n", diag.CodeFieldNotInt, "memory_mb", []string{`"256"`}},
		{"fractional", "memory_mb: 256.5\n", diag.CodeFieldNotInt, "memory_mb", []string{"256.5"}},
		{"bool int", "memory_mb: true\n", diag.CodeFieldNotInt, "memory_mb", []string{"boolean"}},
		{"exponent form", "memory_mb: 1e3\n", diag.CodeFieldNotInt, "memory_mb", []string{"1e3"}},
		{"beyond uint64", "memory_mb: 18446744073709551616\n", diag.CodeIntOutOfRange, "memory_mb", []string{"18446744073709551616", "128", "10240"}},
		{"unbounded overflow", "count: 18446744073709551615\n", diag.CodeIntOutOfRange, "count", []string{"18446744073709551615", "too large"}},
		{"mapping for int", "memory_mb: { a: 1 }\n", diag.CodeFieldNotInt, "memory_mb", []string{"mapping"}},
		{"too small", "memory_mb: 64\n", diag.CodeIntOutOfRange, "memory_mb", []string{"64", "128", "10240"}},
		{"too large", "memory_mb: 99999\n", diag.CodeIntOutOfRange, "memory_mb", []string{"99999", "128", "10240"}},
		{"negative", "memory_mb: -5\n", diag.CodeIntOutOfRange, "memory_mb", []string{"-5"}},
		{"huge", "memory_mb: 18446744073709551615\n", diag.CodeIntOutOfRange, "memory_mb", []string{"18446744073709551615"}},
		{"bare string", "input: S3Event\n", diag.CodeBadTypeRef, "input", []string{`"S3Event"`}},
		{"empty mapping", "input: {}\n", diag.CodeBadTypeRef, "input", nil},
		{"two keys", "input: { aws: S3Event, type: Foo }\n", diag.CodeBadTypeRef, "input", []string{"aws", "type"}},
		{"unknown key", "input: { kind: Foo }\n", diag.CodeBadTypeRef, "input", []string{"kind"}},
		{"a schema where there is none", "input: { schema: index-job }\n", diag.CodeBadTypeRef, "input", []string{"takes no schema", "in schemas"}},
		{"non-string value", "input: { type: 5 }\n", diag.CodeBadTypeRef, "input", []string{"5"}},
		{"unexported", "input: { type: resizeRequest }\n", diag.CodeBadTypeRef, "input", []string{"resizeRequest"}},
		{"digit first", "input: { type: 9x }\n", diag.CodeBadTypeRef, "input", []string{"9x"}},
		{"keyword", "input: { type: func }\n", diag.CodeBadTypeRef, "input", []string{"func"}},
		{"unknown aws", "input: { aws: Nope }\n", diag.CodeUnknownAWSType, "input", []string{"Nope"}},
	}
	for _, c := range cases {
		_, err := parseFake(t, c.body)
		var d *diag.Error
		if !errors.As(err, &d) {
			t.Fatalf("%s: error is not a diagnostic: %v", c.label, err)
		}
		if d.Code != c.code || d.File != "f.yaml" || d.Field != c.field {
			t.Errorf("%s: code/file/field = %q/%q/%q, want %q/f.yaml/%q", c.label, d.Code, d.File, d.Field, c.code, c.field)
		}
		for _, w := range c.wants {
			if !strings.Contains(d.Error(), w) {
				t.Errorf("%s: error %q does not contain %q", c.label, d.Error(), w)
			}
		}
	}
}

// The known names are the next step for the author, so they belong in the hint.
func TestUnknownAWSTypeHintListsKnownNames(t *testing.T) {
	_, err := parseFake(t, "input: { aws: Nope }\n")
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	for _, w := range []string{"S3Event", "SQSEvent"} {
		if !strings.Contains(d.Hint, w) {
			t.Errorf("hint %q does not mention %q", d.Hint, w)
		}
	}
}

func TestTypeRefAccepted(t *testing.T) {
	cases := []struct {
		body string
		want schema.TypeRef
	}{
		{"input: { aws: S3Event }\n", schema.TypeRef{AWS: "S3Event"}},
		{"input: { type: ResizeRequest }\n", schema.TypeRef{Type: "ResizeRequest"}},
	}
	for _, c := range cases {
		d, err := parseFake(t, c.body)
		if err != nil {
			t.Fatalf("%q: %v", c.body, err)
		}
		if got := d.Attrs["input"]; got != c.want {
			t.Errorf("%q: attr = %#v, want %#v", c.body, got, c.want)
		}
	}
}

func TestUnboundedIntSummaryHasNoRangePhrase(t *testing.T) {
	_, err := validateFake(t, fakeFields, "count: 18446744073709551615\n")
	if strings.Contains(err.Error(), "any whole number") || strings.Contains(err.Error(), "outside the allowed range") {
		t.Errorf("unbounded field reports a range: %v", err)
	}
	attrs, err := validateFake(t, fakeFields, "count: 7\n")
	if err != nil || attrs["count"] != 7 {
		t.Errorf("count = %#v, err %v", attrs["count"], err)
	}
}

func TestNumericLookingStringHintsAtPlainDigits(t *testing.T) {
	_, err := validateFake(t, fakeFields, "memory_mb: 1e3\n")
	var d *diag.Error
	if !errors.As(err, &d) || !strings.Contains(d.Hint, "plain digits") {
		t.Errorf("hint = %v", err)
	}
}

// A new FieldType must be handled explicitly; one that is not fails loudly
// instead of passing through unvalidated.
func TestUnknownFieldTypeIsAnInternalError(t *testing.T) {
	fields := []schema.Field{fakeFields[0], {Name: "x", Type: "bogus", Description: "d", Example: "e"}}
	_, err := validateFake(t, fields, "x: 1\n")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeInternal || d.Field != "x" || !strings.Contains(d.Error(), "bogus") {
		t.Errorf("err = %v", err)
	}
}

// A type-ref field without Choices takes only a type of the author's own.
func TestTypeRefWithoutChoices(t *testing.T) {
	fields := []schema.Field{fakeFields[0], {Name: "t", Type: schema.TypeRefType, Description: "d", Example: "{ type: Job }"}}
	attrs, err := validateFake(t, fields, "t: { type: Job }\n")
	if err != nil || attrs["t"] != (schema.TypeRef{Type: "Job"}) {
		t.Errorf("%v, %v", attrs, err)
	}
	_, err = validateFake(t, fields, "t: { aws: SQSEvent }\n")
	if d := diagOf(t, err); d.Code != diag.CodeBadTypeRef || d.Field != "t" || strings.Contains(d.Hint, "aws") {
		t.Errorf("%+v", d)
	}
}

// Catches a kind that declares an impossible range, as soon as the kind is registered.
func TestRegisteredKindFieldsAreUsable(t *testing.T) {
	for _, k := range kind.All() {
		for _, f := range k.Schema().Fields {
			if f.Type == schema.IntType && f.Min != nil && f.Max != nil && *f.Min > *f.Max {
				t.Errorf("%s.%s: Min %d > Max %d", k.Name(), f.Name, *f.Min, *f.Max)
			}
		}
	}
}

// The kind-level Validate hook runs after every field has been validated, sees
// the normalised attrs (type refs already parsed), and its error is reported
// as a diagnostic with the code, field and hint the hook chose.
func TestKindValidateHook(t *testing.T) {
	var seen map[string]any
	k := schema.Kind{Name: "fake", Fields: fakeFields, Validate: func(attrs map[string]any) *schema.FieldError {
		seen = attrs
		if r, ok := attrs["input"].(schema.TypeRef); ok && r.Type == "Bad" {
			return &schema.FieldError{Code: diag.CodeBadTypeRef, Field: "input", Summary: "Bad is reserved", Hint: "rename it"}
		}
		return nil
	}}
	run := func(body string) error {
		var doc map[string]any
		if err := yaml.Unmarshal([]byte("kind: fake\nname: f\n"+body), &doc); err != nil {
			t.Fatal(err)
		}
		delete(doc, "kind") // as parseFile does
		_, err := validateFields("f.yaml", "fake", k, doc)
		return err
	}
	if err := run("input: { type: Good }\n"); err != nil {
		t.Fatalf("good: %v", err)
	}
	if _, ok := seen["input"].(schema.TypeRef); !ok {
		t.Errorf("hook saw %#v, want parsed TypeRef", seen["input"])
	}
	err := run("input: { type: Bad }\n")
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	if d.Code != diag.CodeBadTypeRef || d.File != "f.yaml" || d.Field != "input" || d.Hint != "rename it" || !strings.Contains(d.Error(), "Bad is reserved") {
		t.Errorf("diagnostic = %+v", d)
	}
	// A field-level error wins: the hook never sees invalid attrs.
	seen = nil
	if err := run("memory_mb: 1\n"); err == nil || seen != nil {
		t.Errorf("hook ran despite a field error (err=%v)", err)
	}
}

func lambdaDef(in, out string) string {
	return "kind: lambda\nname: thumb\ndescription: d\ninput: " + in + "\noutput: " + out + "\n"
}

func TestLambdaReservedTypeNames(t *testing.T) {
	cases := []struct{ label, in, out string }{
		{"input is Handler", "{ type: Handler }", "{ type: ResizeResult }"},
		{"output is Handler", "{ aws: S3Event }", "{ type: Handler }"},
		{"input collides with output", "{ type: HTTPRequest }", "{ type: HttpRequest }"},
	}
	for _, c := range cases {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "t.yaml": lambdaDef(c.in, c.out)}), "rdk")
		var d *diag.Error
		if !errors.As(err, &d) {
			t.Errorf("%s: error is not a diagnostic: %v", c.label, err)
			continue
		}
		if d.Code != diag.CodeBadTypeRef || !strings.Contains(strings.ToLower(d.Hint), "rename") {
			t.Errorf("%s: code/hint = %q/%q, want bad-type-ref with a rename hint", c.label, d.Code, d.Hint)
		}
	}
	for _, ok := range [][2]string{
		{"{ type: ResizeRequest }", "{ type: ResizeResult }"},
		{"{ type: Same }", "{ type: Same }"}, // one type used twice is one seed file
		{"{ type: HandlerV2 }", "{ aws: SQSEvent }"},
	} {
		if _, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "t.yaml": lambdaDef(ok[0], ok[1])}), "rdk"); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
}

func TestHookWithUnregisteredCodeIsInternal(t *testing.T) {
	for _, code := range []string{"no-such-code", ""} {
		k := schema.Kind{Name: "fake", Fields: fakeFields, Validate: func(map[string]any) *schema.FieldError {
			return &schema.FieldError{Code: code, Field: "name", Summary: "x"}
		}}
		_, err := validateFields("f.yaml", "fake", k, map[string]any{"name": "f"})
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != diag.CodeInternal || !strings.Contains(d.Hint, "rdk bug") {
			t.Errorf("code %q: err = %v, want internal diagnostic", code, err)
		}
	}
}

func TestStringMaxLen(t *testing.T) {
	f := []schema.Field{{Name: "name", Type: schema.StringType, Required: true, Description: "n", Example: "x"},
		{Name: "description", Type: schema.StringType, MaxLen: 5, Description: "d", Example: "x"}}
	if _, err := validateFake(t, f, "description: abcde\n"); err != nil {
		t.Errorf("at limit: %v", err)
	}
	if _, err := validateFake(t, f, "description: éééééé\n"); err == nil {
		t.Error("6 characters accepted") // counted in characters, not bytes
	}
	_, err := validateFake(t, f, "description: abcdef\n")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeStringTooLong || d.Field != "description" {
		t.Errorf("err = %v, want string-too-long on description", err)
	}
}

// The project name is prefixed onto names later (naming policy), so it follows
// the resource-name rule, not free text.
func TestConfigNameFollowsTheResourceNameRule(t *testing.T) {
	for _, ok := range []string{"demo", "my-service", "a1"} {
		if _, _, err := Dir(memWith(t, map[string]string{"config.yaml": fmt.Sprintf("kind: config\nname: %s\n", ok)}), "rdk"); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"Acme, Inc.", "demo-${env}", "café", "-x", "x-", "My_Project", "9lives"} {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": fmt.Sprintf("kind: config\nname: %q\n", bad)}), "rdk")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != diag.CodeFieldNotIdentifier || d.File != "config.yaml" || d.Field != "name" {
			t.Errorf("%q: err = %v, want field-not-identifier on config.yaml name", bad, err)
		}
	}
}

// The project name is capped at 20 characters so that naming policy can compose
// <project>-<env>-<name> within AWS's 64-character function and role names,
// leaving 32 for a Lambda's own name. MaxLen therefore applies to
// IdentifierType fields, not only StringType.
func TestConfigNameIsAtMostTwentyCharacters(t *testing.T) {
	ok := strings.Repeat("a", 20)
	if _, _, err := Dir(memWith(t, map[string]string{"config.yaml": "kind: config\nname: " + ok + "\n"}), "rdk"); err != nil {
		t.Errorf("20 characters rejected: %v", err)
	}
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": "kind: config\nname: " + ok + "b\n"}), "rdk")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeStringTooLong || d.File != "config.yaml" || d.Field != "name" {
		t.Fatalf("21 characters: err = %v, want string-too-long on config.yaml name", err)
	}
	if !strings.Contains(d.Error(), "21") || !strings.Contains(d.Error(), "20") {
		t.Errorf("message does not give the length and the limit: %v", d)
	}
}

func TestBadConfigNameHintSuggestsASlug(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": "kind: config\nname: \"Acme, Inc.\"\n"}), "rdk")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeFieldNotIdentifier {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(d.Hint, "e.g. acme-inc") {
		t.Errorf("hint = %q, want it to suggest acme-inc", d.Hint)
	}
	// A name the slug cannot improve keeps the generic example.
	_, _, err = Dir(memWith(t, map[string]string{"config.yaml": "kind: config\nname: \"\"\n"}), "rdk")
	if !errors.As(err, &d) || !strings.Contains(d.Hint, "photo-store") && !strings.Contains(d.Hint, "e.g. project") {
		t.Errorf("empty name hint = %v", d)
	}
}

func TestBoolField(t *testing.T) {
	fields := []schema.Field{
		{Name: "name", Type: schema.IdentifierType, Description: "d", Example: "a"},
		{Name: "on", Type: schema.BoolType, Default: true, Description: "d", Example: "false"},
	}
	for body, want := range map[string]any{"on: true\n": true, "on: false\n": false, "": true} {
		attrs, err := validateFake(t, fields, body)
		if err != nil || attrs["on"] != want {
			t.Errorf("%q: on = %#v, %v; want %v", body, attrs["on"], err, want)
		}
	}
	for body, shown := range map[string]string{
		"on: \"false\"\n": `string "false"`, "on: no\n": `string "no"`, "on: 0\n": "0", "on: null\n": "null", "on:\n": "null", "on: [true]\n": "list", "on: {a: true}\n": "map",
	} {
		_, err := validateFake(t, fields, body)
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != diag.CodeFieldNotBool || d.Field != "on" {
			t.Errorf("%q: err = %v", body, err)
			continue
		}
		if !strings.Contains(d.Summary, shown) || !strings.Contains(d.Hint, "on: false") || !strings.Contains(d.Hint, "without quotes") {
			t.Errorf("%q: summary %q, hint %q", body, d.Summary, d.Hint)
		}
	}
}
