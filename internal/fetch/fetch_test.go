package fetch

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

const (
	configYAML = "kind: config\nname: client\n"
	mailerYAML = "kind: external-api\nname: mailer\ndescription: Sends mail\nproject: acme-mail\naddress: api\nopenapi: https://mail.example/openapi.json\n"
	coreYAML   = "kind: external-api\nname: core\ndescription: Notes\nproject: acme-core\naddress: api\nopenapi: { default: https://core.example/openapi.json, prod: https://core.example/prod.json }\n"
	postYAML   = "kind: lambda\nname: post\ndescription: d\ninput: { type: In }\noutput: { type: Out }\nconnections: { mailer: [{ calls: [sendLetter] }] }\n"

	letters = `"/letters": {"post": {"operationId": "sendLetter", "security": [{"aws": []}], "responses": {"200": {"description": "d"}}}}`
	stamps  = `"/stamps": {"get": {"operationId": "listStamps", "security": [{"aws": []}], "responses": {"200": {"description": "d"}}}}`

	mailerCopy = "rdk-fetched/mailer/openapi.json"
)

func init() { testkit.OwnModule() }

func document(version string, paths ...string) string {
	return `{"openapi": "3.1.0", "info": {"title": "t", "version": "` + version + `"}, "components": {"securitySchemes": {"aws": {"type": "http", "scheme": "aws4-hmac-sha256"}}},
 "paths": {` + strings.Join(paths, ",") + `}}`
}

func repo(t *testing.T, files map[string]string) *repofs.Mem {
	t.Helper()
	m := repofs.NewMem()
	for name, text := range files {
		if err := m.Seed(name, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func serving(files map[string]string) Getter {
	return func(_ context.Context, address string) ([]byte, error) {
		if text, ok := files[address]; ok {
			return []byte(text), nil
		}
		return nil, errors.New("the status is 404")
	}
}

func copies(m *repofs.Mem) []string {
	var out []string
	for name := range m.Files() {
		if strings.HasPrefix(name, "rdk-fetched/") {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// problems is every diagnostic of an error.
func problems(t *testing.T, err error) []diag.Diagnostic {
	t.Helper()
	if err == nil {
		return nil
	}
	list := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		list = joined.Unwrap()
	}
	var out []diag.Diagnostic
	for _, err := range list {
		var d *diag.Error
		if !errors.As(err, &d) {
			t.Fatalf("not a diagnostic: %v", err)
		}
		out = append(out, d.Diagnostic)
	}
	return out
}

func summaries(ds []diag.Diagnostic) string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Code+" "+d.File+": "+d.Summary+" | "+d.Hint)
	}
	return strings.Join(out, "\n")
}

func TestFetchBeforeTheFirstCopyAndAfter(t *testing.T) {
	m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/mailer.yaml": mailerYAML, "rdk/core.yaml": coreYAML, "rdk/post.yaml": postYAML, "go.mod": "module example.com/x\n",
		"rdk-fetched/README.md": "mine", "rdk-fetched/gone/openapi.json": "{}", "rdk-fetched/mailer/openapi.prod.json": "{}"})
	served := map[string]string{"https://mail.example/openapi.json": document("1", letters, stamps), "https://core.example/openapi.json": document("1", stamps), "https://core.example/prod.json": document("1", stamps)}
	get := func(ctx context.Context, address string) ([]byte, error) { return serving(served)(ctx, address) }

	report, err := Run(t.Context(), m, get, []string{"mailer"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"rdk-fetched/README.md", "rdk-fetched/gone/openapi.json", mailerCopy}; !slices.Equal(copies(m), want) {
		t.Errorf("after one name: %q", copies(m))
	}
	if len(report.Files) != 2 || !strings.Contains(report.Files[0].Summary, "a new copy of https://mail.example/openapi.json") || !strings.Contains(report.Files[1].Summary, "deleted") {
		t.Errorf("%s", summaries(report.Files))
	}
	report, err = Run(t.Context(), m, get, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"rdk-fetched/README.md", "rdk-fetched/core/openapi.default.json", "rdk-fetched/core/openapi.prod.json", mailerCopy}; !slices.Equal(copies(m), want) {
		t.Errorf("after all: %q", copies(m))
	}
	if !strings.Contains(report.Done.Summary, "wrote 2 files to rdk-fetched/, left 1 as it was, and deleted 1. Run rdk apply") {
		t.Error(report.Done.Summary)
	}
	if _, err := apply.Run(m, "test"); err != nil {
		t.Errorf("apply cannot use what fetch wrote: %v", err)
	}

	// The same content in another form is the same file.
	served["https://mail.example/openapi.json"] = strings.ReplaceAll(document("1", stamps, letters), " ", "\n  ")
	report, err = Run(t.Context(), m, get, nil)
	if err != nil || len(report.Files) != 0 || !strings.HasPrefix(report.Done.Summary, "rdk fetch: wrote 0 files") {
		t.Errorf("%v, %s %s", err, summaries(report.Files), report.Done.Summary)
	}

	served["https://mail.example/openapi.json"] = document("2", strings.Replace(letters, `"200"`, `"201"`, 1))
	report, err = Run(t.Context(), m, get, nil)
	if err != nil || len(report.Files) != 1 {
		t.Fatalf("%v, %s", err, summaries(report.Files))
	}
	for _, want := range []string{`version "1" before, "2" now`, `this project's connections name what has changed: the call "sendLetter" has changed`, `And: `, `"listStamps"`} {
		if !strings.Contains(report.Files[0].Summary, want) {
			t.Errorf("%q has no %q", report.Files[0].Summary, want)
		}
	}
}

// If one file cannot be had, or used, none is written, and every reason is given.
func TestFetchWritesAllOrNothing(t *testing.T) {
	files := map[string]string{"rdk/config.yaml": configYAML, "rdk/mailer.yaml": mailerYAML, "rdk/core.yaml": coreYAML, "rdk-fetched/gone/openapi.json": "{}"}
	m := repo(t, files)
	before := maps.Clone(m.Files())
	_, err := Run(t.Context(), m, serving(map[string]string{"https://mail.example/openapi.json": "<html>\x1b[31mlog in", "https://core.example/prod.json": document("1", stamps)}), nil)
	got := summaries(problems(t, err))
	for _, want := range []string{
		"fetch-failed core.yaml: could not get https://core.example/openapi.json: the status is 404",
		"fetched-unusable mailer.yaml: what is at https://mail.example/openapi.json is not an OpenAPI document",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s\nhas no %q", got, want)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("a stranger's text reached the terminal: %q", got)
	}
	if !maps.EqualFunc(before, m.Files(), slices.Equal) {
		t.Errorf("it changed the repository: %q", copies(m))
	}
}

func TestFetchNames(t *testing.T) {
	m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/mailer.yaml": mailerYAML, "rdk/photos.yaml": "kind: s3-bucket\nname: photos\ndescription: d\n"})
	for name, want := range map[string]string{"mailr": `did you mean "mailer"?`, "photos": "its kind is s3-bucket", "other": "name one of these, or none for all: mailer", "../x": "there is no definition"} {
		for _, do := range []func(context.Context, repofs.Store, Getter, []string) (Report, error){Run, Check} {
			_, err := do(t.Context(), m, nil, []string{name})
			if ds := problems(t, err); len(ds) != 1 || ds[0].Code != diag.CodeFetchNameUnknown || !strings.Contains(summaries(ds), want) {
				t.Errorf("%s: %s", name, summaries(ds))
			}
		}
	}
}

func TestFetchIsBlockedByALock(t *testing.T) {
	m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/mailer.yaml": mailerYAML})
	if _, err := m.HoldLock("mine"); err != nil {
		t.Fatal(err)
	}
	_, err := Run(t.Context(), m, serving(map[string]string{"https://mail.example/openapi.json": document("1", letters)}), nil)
	if ds := problems(t, err); len(ds) != 1 || ds[0].Code != diag.CodeApplyLocked || len(copies(m)) > 0 {
		t.Errorf("%s", summaries(ds))
	}
}

func TestCheck(t *testing.T) {
	const where = "https://mail.example/openapi.json"
	saved := document("1", letters, stamps)
	for name, c := range map[string]struct {
		now             string
		errors, warning string
	}{
		"the same":              {now: document("1", stamps, letters)},
		"only another version":  {now: document("2", letters, stamps), warning: diag.CodeFetchOutdated},
		"another call":          {now: document("2", letters), warning: `(version "1" in the copy, "2" now): `},
		"the words of the call": {now: document("1", strings.Replace(letters, `"d"`, `"other"`, 1), stamps), warning: "run rdk fetch"},
		"the call":              {now: document("2", strings.Replace(letters, "post", "put", 1), stamps), errors: `(version "1" in the copy, "2" now): the call "sendLetter" has changed`},
		"the call is gone":      {now: document("2", stamps), errors: "not there any more"},
		"both":                  {now: document("2"), errors: "not there any more", warning: `"listStamps"`},
		"nothing there":         {warning: "was not compared with https://mail.example/openapi.json: the status is 404"},
		"a page":                {now: "<html>", warning: diag.CodeFetchUnchecked},
	} {
		t.Run(name, func(t *testing.T) {
			m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/mailer.yaml": mailerYAML, "rdk/post.yaml": postYAML})
			served := map[string]string{where: saved}
			if _, err := Run(t.Context(), m, serving(served), nil); err != nil {
				t.Fatal(err)
			}
			before := maps.Clone(m.Files())
			if served[where] = c.now; c.now == "" {
				delete(served, where)
			}
			report, err := Check(t.Context(), m, serving(served), nil)
			ds := problems(t, err)
			if got := summaries(ds); (c.errors == "") != (got == "") || !strings.Contains(got, c.errors) || got != "" && ds[0].Code != diag.CodeFetchChanged {
				t.Errorf("errors: %s", got)
			}
			if got := summaries(report.Warnings); (c.warning == "") != (got == "") || !strings.Contains(strings.ToLower(got), strings.ToLower(c.warning)) {
				t.Errorf("warnings: %s", got)
			}
			if !maps.EqualFunc(before, m.Files(), slices.Equal) {
				t.Error("it wrote something")
			}
		})
	}
	m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/mailer.yaml": mailerYAML})
	_, err := Check(t.Context(), m, serving(nil), nil)
	if ds := problems(t, err); len(ds) != 1 || ds[0].Code != diag.CodeFetchedMissing {
		t.Errorf("with no copy: %s", summaries(ds))
	}
}
