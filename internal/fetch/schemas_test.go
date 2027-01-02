package fetch

import (
	"archive/tar"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
)

const (
	sendsYAML  = "kind: external-schemas\nname: post\ndescription: d\nrepository: https://github.com/acme/post\nversion: v1.2.0\n"
	postAt     = "https://codeload.github.com/acme/post/tar.gz/refs/tags/v1.2.0"
	postAt2    = "https://codeload.github.com/acme/post/tar.gz/refs/tags/v2.0.0"
	boxYAML    = "description: A mailbox\ntype: object\nrequired: [account]\nproperties:\n  account: { type: string }\n  folder: { type: string }\n"
	indexYAML  = "description: To index\ntype: object\nrequired: [type, box]\nproperties:\n  type: { const: index }\n  box: { $ref: box.yaml }\n"
	indexCopy  = "rdk-fetched/post/index.yaml"
	postRecord = "rdk-fetched/post/record.json"
)

// sends is an archive of a repository with these files in schemas/, and things beside them that are none.
func sends(t *testing.T, commit string, files map[string]string) string {
	t.Helper()
	entries := []entry{{"", "", tar.TypeDir}, {"go.mod", "module x\n", 0}, {"rdk/", "", tar.TypeDir}, {"rdk/jobs.yaml", "kind: queue\n", 0},
		{"schemas/", "", tar.TypeDir}, {"schemas/README.md", "x", 0}, {"schemas/old/", "", tar.TypeDir}, {"schemas/old/a.yaml", "x", 0}, {"schemas/.index.yaml.swp", "x", 0}}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		entries = append(entries, entry{"schemas/" + name, files[name], 0})
	}
	return packed(t, commit, entries...)
}

func TestFetchSharedSchemas(t *testing.T) {
	m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/post.yaml": sendsYAML, "go.mod": "module example.com/x\n",
		"rdk/worker.yaml": "kind: lambda\nname: worker\ndescription: d\n",
		"rdk/jobs.yaml":   "kind: queue\nname: jobs\ndescription: d\nconnections: { worker: [{ schemas: [post/index] }] }\n"})
	served := map[string]string{postAt: sends(t, oneCommit, map[string]string{"index.yaml": strings.ReplaceAll(indexYAML, "\n", "\r\n"), "box.yaml": boxYAML})}
	report, err := Run(t.Context(), m, serving(served), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"rdk-fetched/post/box.yaml", indexCopy, postRecord}; !slices.Equal(copies(m), want) {
		t.Errorf("%q", copies(m))
	}
	if string(m.Files()[indexCopy]) != indexYAML {
		t.Errorf("the copy: %q", m.Files()[indexCopy])
	}
	got := summaries(report.Files)
	for _, want := range []string{"a new copy of schemas/index.yaml in https://github.com/acme/post at v1.2.0", "index: properties.type.const is new: "} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if result, err := apply.Run(m, "test"); err != nil || strings.Contains(summaries(result.Warnings), diag.CodeFetchedUnwanted) {
		t.Fatalf("apply cannot use what fetch wrote: %v, %s", err, summaries(result.Warnings))
	}
	if types := string(m.Files()["rdk-managed/schemas/post/types.go"]); !strings.Contains(types, "package postschemas") || !strings.Contains(types, "type Index struct") {
		t.Errorf("the types:\n%s", types)
	}
	if report, err = Run(t.Context(), m, serving(served), nil); err != nil || len(report.Files) != 0 {
		t.Errorf("again: %v, %s", err, summaries(report.Files))
	}

	// Another version says each rule that is not as before, and nothing of a text that is only for people.
	m.Files()["rdk/post.yaml"] = []byte(strings.Replace(sendsYAML, "v1.2.0", "v2.0.0", 1))
	if _, err := apply.Run(m, "test"); err == nil || !strings.Contains(err.Error(), "are of https://github.com/acme/post at v1.2.0, and the definition asks for") {
		t.Errorf("apply after a change of version: %v", err)
	}
	served[postAt2] = sends(t, twoCommit, map[string]string{"index.yaml": strings.Replace(indexYAML, "To index", "Other", 1),
		"box.yaml": strings.Replace(strings.Replace(boxYAML, "  folder: { type: string }\n", "", 1), "account: { type: string }", "account: { type: integer }\n  description: { type: string }", 1)})
	if report, err = Run(t.Context(), m, serving(served), nil); err != nil {
		t.Fatal(err)
	}
	var values []string
	for _, f := range report.Files {
		if f.Code == diag.CodeFetchedValue {
			values = append(values, f.Summary)
			if f.Attrs[0] != diag.Str("schema", "box") {
				t.Errorf("%+v", f)
			}
		}
	}
	if want := []string{"box: properties.account.type is integer, and was string", "box: properties.description.type is new: string", "box: properties.folder.type is gone, and was string"}; !slices.Equal(values, want) {
		t.Errorf("%q", values)
	}

	// A tag that somebody moved.
	served[postAt2] = sends(t, oneCommit, map[string]string{"index.yaml": indexYAML, "box.yaml": boxYAML})
	if report, err = Run(t.Context(), m, serving(served), nil); err != nil || !strings.Contains(summaries(report.Files), "the tag v2.0.0 was moved") {
		t.Errorf("%v\n%s", err, summaries(report.Files))
	}
}

func TestSchemasThatCannotBeUsed(t *testing.T) {
	with := func(name, text string) string {
		return sends(t, oneCommit, map[string]string{"index.yaml": indexYAML, "box.yaml": boxYAML, name: text})
	}
	for name, c := range map[string]struct{ archive, says string }{
		"no schemas":             {sends(t, oneCommit, nil), "there is no schema in schemas/"},
		"a link":                 {packed(t, oneCommit, entry{"schemas/box.yaml", "", tar.TypeSymlink}), "schemas/box.yaml is a link"},
		"another ending":         {with("more.yml", boxYAML), "schemas/more.yml has no name for a schema"},
		"a capital":              {with("More.yaml", boxYAML), "schemas/More.yaml has no name for a schema"},
		"the record's name":      {with("record.json", "{}"), "has the name of rdk's own record"},
		"the same one twice":     {with("box.json", `{"type":"object"}`), "box"},
		"one that is not there":  {sends(t, oneCommit, map[string]string{"index.yaml": indexYAML}), "index.yaml:6: "},
		"a way out":              {with("more.yaml", "type: object\nproperties:\n  a: { $ref: ../rdk/jobs.yaml }\n"), "more.yaml:3: "},
		"a text with an escape":  {with("more.yaml", "type: \"\\e[31m\"\n"), "more.yaml:1: "},
		"what rdk does not know": {with("more.yaml", "type: object\npatternProperties: { a: { type: string } }\n"), "more.yaml:2: "},
	} {
		t.Run(name, func(t *testing.T) {
			m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/post.yaml": sendsYAML})
			_, err := Run(t.Context(), m, serving(map[string]string{postAt: c.archive}), nil)
			ds := problems(t, err)
			got := summaries(ds)
			if len(ds) == 0 || ds[0].Code != diag.CodeFetchedUnusable || ds[0].File != "post.yaml" || !strings.Contains(got, c.says) || strings.Contains(got, "\x1b") {
				t.Errorf("%q does not say %q", got, c.says)
			}
			if len(copies(m)) > 0 {
				t.Errorf("it wrote %q", copies(m))
			}
		})
	}
}

func TestCheckSharedSchemas(t *testing.T) {
	both := map[string]string{"index.yaml": indexYAML, "box.yaml": boxYAML}
	m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/post.yaml": sendsYAML})
	served := map[string]string{postAt: sends(t, oneCommit, both)}
	if _, err := Run(t.Context(), m, serving(served), nil); err != nil {
		t.Fatal(err)
	}
	if report, err := Check(t.Context(), m, serving(served), nil); err != nil || len(report.Warnings) != 0 {
		t.Errorf("the same: %v, %s", err, summaries(report.Warnings))
	}
	served[postAt] = sends(t, twoCommit, both)
	if report, err := Check(t.Context(), m, serving(served), nil); err != nil || !strings.Contains(summaries(report.Warnings), "with the same schemas") {
		t.Errorf("another commit: %v, %s", err, summaries(report.Warnings))
	}
	served[postAt] = sends(t, twoCommit, map[string]string{"index.yaml": indexYAML, "box.yaml": boxYAML + "additionalProperties: false\n"})
	if _, err := Check(t.Context(), m, serving(served), nil); err == nil || !strings.Contains(err.Error(), "box.yaml is not the same") {
		t.Errorf("another rule: %v", err)
	}
	m.Files()[indexCopy] = []byte(indexYAML + "# mine\n")
	if _, err := Check(t.Context(), m, serving(served), nil); err == nil || !strings.Contains(err.Error(), "it was changed after rdk fetch copied it") {
		t.Errorf("an edited copy: %v", err)
	}
}
