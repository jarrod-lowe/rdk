package fetch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
)

const (
	rulesYAML  = "kind: external-policies\nname: house-rules\ndescription: d\nrepository: https://github.com/acme/rdk-policies\nversion: v1.2.0\n"
	rulesAt    = "https://codeload.github.com/acme/rdk-policies/tar.gz/refs/tags/v1.2.0"
	rulesAt2   = "https://codeload.github.com/acme/rdk-policies/tar.gz/refs/tags/v2.0.0"
	oneCommit  = "1111111111111111111111111111111111111111"
	twoCommit  = "2222222222222222222222222222222222222222"
	functions  = "kind: policy/lambda\nname: functions\ndescription: d\nsizes:\n  large: { memory_mb: { default: 384, prod: 512 } }\ndefaults:\n  log_retention_days: { default: 30, prod: 365 }\n"
	rulesCopy  = "rdk-fetched/house-rules/functions.yaml"
	recordCopy = "rdk-fetched/house-rules/record.json"
)

// entry is one thing in an archive.
type entry struct {
	name, text string
	typ        byte // a file if it is 0
}

// packed is an archive as GitHub makes them.
func packed(t *testing.T, commit string, entries ...entry) string {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	put := func(h *tar.Header, text string) {
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if commit != "" {
		put(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": commit}}, "")
	}
	for _, e := range entries {
		h := &tar.Header{Typeflag: e.typ, Name: "acme-rdk-policies-1/" + e.name, Mode: 0o644, Size: int64(len(e.text))}
		if e.typ == 0 {
			h.Typeflag = tar.TypeReg
		}
		if e.typ == tar.TypeSymlink || e.typ == tar.TypeLink {
			h.Linkname = "/etc/passwd"
		}
		put(h, e.text)
	}
	if err := errors.Join(w.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// policies is an archive of a source that rdk init made, with these files in rdk/.
func policies(t *testing.T, commit string, files map[string]string) string {
	t.Helper()
	entries := []entry{{"", "", tar.TypeDir}, {"README.md", "x", 0}, {"link", "", tar.TypeSymlink}, {"rdk/", "", tar.TypeDir}, {"rdk/config.yaml", "kind: config\nname: rules\n", 0},
		{"rdk/deployments/", "", tar.TypeDir}, {"rdk/deployments/github.com/acme/x.yaml", "github: {}\n", 0}}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		entries = append(entries, entry{"rdk/" + name, files[name], 0})
	}
	return packed(t, commit, entries...)
}

func TestFetchSharedPolicies(t *testing.T) {
	m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/house-rules.yaml": rulesYAML, "rdk/mailer.yaml": mailerYAML, "go.mod": "module example.com/x\n",
		"rdk/post.yaml": "kind: lambda\nname: post\ndescription: d\ninput: { type: In }\noutput: { type: Out }\nsize_policy: large\n"})
	served := map[string]string{"https://mail.example/openapi.json": document("1", letters),
		rulesAt: policies(t, oneCommit, map[string]string{"functions.yaml": strings.ReplaceAll(functions, "\n", "\r\n"), "old.yaml": "kind: policy/lambda\nname: old\ndescription: d\nsizes:\n  huge: { memory_mb: { default: 384, prod: 512 } }\n"})}
	report, err := Run(t.Context(), m, serving(served), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{rulesCopy, "rdk-fetched/house-rules/old.yaml", recordCopy, mailerCopy}; !slices.Equal(copies(m), want) {
		t.Errorf("%q", copies(m))
	}
	if string(m.Files()[rulesCopy]) != functions {
		t.Errorf("the copy: %q", m.Files()[rulesCopy])
	}
	for _, want := range []string{"\"repository\": \"https://github.com/acme/rdk-policies\"", "\"version\": \"v1.2.0\"", oneCommit, "\"functions.yaml\": \""} {
		if !strings.Contains(string(m.Files()[recordCopy]), want) {
			t.Errorf("the record has no %s:\n%s", want, m.Files()[recordCopy])
		}
	}
	got := summaries(report.Files)
	for _, want := range []string{"fetched-file " + rulesCopy + ": a new copy of rdk/functions.yaml in https://github.com/acme/rdk-policies at v1.2.0", "policy/lambda: sizes.large.memory_mb.prod is new: 512", "wrote"} {
		if !strings.Contains(got+report.Done.Summary, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if !strings.Contains(report.Done.Summary, "wrote 4 files to rdk-fetched/, left 0 as before, and deleted 0") {
		t.Error(report.Done.Summary)
	}
	if result, err := apply.Run(m, "test"); err != nil || strings.Contains(summaries(result.Warnings), diag.CodeFetchedUnwanted) {
		t.Errorf("apply cannot use what fetch wrote: %v, %s", err, summaries(result.Warnings))
	}
	if report, err = Run(t.Context(), m, serving(served), nil); err != nil || len(report.Files) != 0 || !strings.Contains(report.Done.Summary, "left 4 as before") {
		t.Errorf("again: %v, %s, %s", err, summaries(report.Files), report.Done.Summary)
	}

	// Another version. The value of the file that is gone is in another now, and has not changed.
	m.Files()["rdk/house-rules.yaml"] = []byte(strings.Replace(rulesYAML, "v1.2.0", "v2.0.0", 1))
	if _, err := apply.Run(m, "test"); err == nil || !strings.Contains(err.Error(), "are of https://github.com/acme/rdk-policies at v1.2.0, and the definition asks for") {
		t.Errorf("apply after a change of version: %v", err)
	}
	served[rulesAt2] = policies(t, twoCommit, map[string]string{"functions.yaml": "kind: policy/lambda\nname: functions\ndescription: other\nsizes:\n  large: { memory_mb: { default: 384, prod: 1024 } }\n  huge: { memory_mb: { default: 384, prod: 512 } }\ndefaults:\n  log_retention_days: { default: 30 }\n  timeout_seconds: { default: 20 }\n"})
	report, err = Run(t.Context(), m, serving(served), []string{"house-rules"})
	if err != nil {
		t.Fatal(err)
	}
	var values []string
	for _, f := range report.Files {
		if f.Code == diag.CodeFetchedValue {
			values = append(values, f.Summary)
			if f.File != rulesCopy {
				t.Errorf("%+v", f)
			}
		}
	}
	if want := []string{"policy/lambda: defaults.log_retention_days.prod is gone, and was 365", "policy/lambda: defaults.timeout_seconds.default is new: 20", "policy/lambda: sizes.large.memory_mb.prod is 1024, and was 512"}; !slices.Equal(values, want) {
		t.Errorf("%q", values)
	}
	got = summaries(report.Files)
	for _, want := range []string{"old.yaml: deleted", "the copies are of https://github.com/acme/rdk-policies at v2.0.0 now, and were of https://github.com/acme/rdk-policies at v1.2.0"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if want := []string{rulesCopy, recordCopy, mailerCopy}; !slices.Equal(copies(m), want) {
		t.Errorf("%q", copies(m))
	}

	// A tag that somebody moved.
	served[rulesAt2] = policies(t, oneCommit, map[string]string{"functions.yaml": functions})
	if report, err = Run(t.Context(), m, serving(served), nil); err != nil || !strings.Contains(summaries(report.Files), "the tag v2.0.0 was moved: its commit was "+twoCommit+" before, and is "+oneCommit+" now") {
		t.Errorf("%v\n%s", err, summaries(report.Files))
	}
}

const classes = "kind: policy/data-classification\nname: classes\ndescription: d\n"

// A source can have only levels, whose classifications each project has of its own.
func TestFetchClassifications(t *testing.T) {
	for name, text := range map[string]string{
		"classifications": classes + "classifications: { protected: { description: Mail, regions: anywhere } }\n",
		"only levels":     classes + "findings: { not_classified: warning }\n",
	} {
		m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/house-rules.yaml": rulesYAML})
		report, err := Run(t.Context(), m, serving(map[string]string{rulesAt: policies(t, oneCommit, map[string]string{"classes.yaml": text})}), nil)
		if err != nil || !strings.Contains(summaries(report.Files), "policy/data-classification: ") || !strings.Contains(summaries(report.Files), " is new: ") {
			t.Errorf("%s: %v, %s", name, err, summaries(report.Files))
		}
	}
}

// A stranger's archive writes nothing if anything is wrong with it, and none of its text reaches a terminal.
func TestASourceThatCannotBeUsed(t *testing.T) {
	good := entry{"rdk/functions.yaml", functions, 0}
	file := func(name, text string) string { return packed(t, oneCommit, good, entry{name, text, 0}) }
	var many []entry
	for i := range contents["external-policies"].most + 1 {
		many = append(many, entry{fmt.Sprintf("rdk/p%d.yaml", i), functions, 0})
	}
	whole := packed(t, oneCommit, good)
	for name, c := range map[string]struct {
		archive, code, says string
	}{
		"no such tag":                 {"", diag.CodeFetchFailed, "could not get https://github.com/acme/rdk-policies at v1.2.0: the status is 404"},
		"a page":                      {"<html>\x1b[31m", diag.CodeFetchedUnusable, "not a whole archive"},
		"a part of it":                {whole[:len(whole)-20], diag.CodeFetchedUnusable, "not a whole archive"},
		"no commit":                   {packed(t, "", good), diag.CodeFetchedUnusable, "which commit"},
		"another comment":             {packed(t, "\x1b[31m", good), diag.CodeFetchedUnusable, "which commit"},
		"no policies":                 {policies(t, oneCommit, nil), diag.CodeFetchedUnusable, "there is no policy in rdk/"},
		"a link":                      {packed(t, oneCommit, good, entry{"rdk/more.yaml", "", tar.TypeSymlink}), diag.CodeFetchedUnusable, "rdk/more.yaml is a link"},
		"a hard link":                 {packed(t, oneCommit, good, entry{"rdk/config.yaml", "", tar.TypeLink}), diag.CodeFetchedUnusable, "rdk/config.yaml is a link"},
		"a link in place of rdk/":     {packed(t, oneCommit, entry{"rdk", "", tar.TypeSymlink}), diag.CodeFetchedUnusable, "rdk is not a directory"},
		"a way out":                   {file("rdk/../../x.yaml", functions), diag.CodeFetchedUnusable, "unsafe name"},
		"a way out, of Windows":       {file(`rdk/..\x.yaml`, functions), diag.CodeFetchedUnusable, "unsafe name"},
		"a directory":                 {file("rdk/more/a.yaml", functions), diag.CodeFetchedUnusable, "rdk/more is a directory"},
		"another sort of file":        {file("rdk/README.md", "x"), diag.CodeFetchedUnusable, "rdk/README.md is not a policy"},
		"a hidden file":               {file("rdk/.x.yaml", "x"), diag.CodeFetchedUnusable, "rdk/.x.yaml is not a policy"},
		"a name with other things":    {file("rdk/\x1b[31m.yaml", "x"), diag.CodeFetchedUnusable, "is not a policy"},
		"the same name":               {file("rdk/functions.yaml", functions), diag.CodeFetchedUnusable, "is there twice"},
		"almost the same name":        {file("rdk/Functions.yaml", functions), diag.CodeFetchedUnusable, "is there twice"},
		"a large policy":              {file("rdk/more.yaml", strings.Repeat("#", maxFile+1)), diag.CodeFetchedUnusable, "rdk/more.yaml is larger than 256 KiB"},
		"too many":                    {packed(t, oneCommit, many...), diag.CodeFetchedUnusable, "more than 100 policies"},
		"a resource":                  {file("rdk/photos.yaml", "kind: s3-bucket\nname: photos\ndescription: d\n"), diag.CodeFetchedUnusable, "rdk/photos.yaml: its kind is s3-bucket, and only a policy can be shared"},
		"a source of its own":         {file("rdk/other.yaml", rulesYAML), diag.CodeFetchedUnusable, "its kind is external-policies"},
		"the same policy's name":      {file("rdk/more.yaml", functions), diag.CodeFetchedUnusable, `the name "functions" is also that of rdk/functions.yaml`},
		"a kind of a newer rdk":       {file("rdk/more.yaml", "kind: policy/\"\x1b[31m\"\nname: x\ndescription: d\n"), diag.CodeFetchedUnusable, "upgrade rdk"},
		"a setting of a newer rdk":    {file("rdk/more.yaml", "kind: policy/lambda\nname: x\ndescription: d\ndefaults: { colour: { default: red } }\n"), diag.CodeFetchedUnusable, "upgrade rdk"},
		"not YAML":                    {file("rdk/more.yaml", "kind: [\x1b[31m"), diag.CodeFetchedUnusable, "rdk/more.yaml: "},
		"a size without prod":         {file("rdk/more.yaml", "kind: policy/lambda\nname: x\ndescription: d\nsizes: { small: { memory_mb: { dev: 128, stage: 128 } } }\n"), diag.CodeFetchedUnusable, "no value for the type prod"},
		"a default of another's":      {file("rdk/more.yaml", "kind: policy/s3-bucket\nname: x\ndescription: d\ndefaults: { retention: { default: keep } }\n"), diag.CodeFetchedUnusable, `is "keep", which no policy defines`},
		"the same size, twice":        {file("rdk/more.yaml", strings.Replace(functions, "name: functions", "name: more", 1)), diag.CodeFetchedUnusable, `the size "large" is also defined in rdk/functions.yaml`},
		"an exception for a resource": {file("rdk/more.yaml", classes+"exceptions: [{ resource: photos, finding: not_classified, level: ignore, reason: Only made-up data }]\n"), diag.CodeFetchedUnusable, "a shared policy cannot have exceptions"},
		"a level for no kind":         {file("rdk/more.yaml", classes+"findings_by_kind: { lamda: { not_classified: ignore } }\n"), diag.CodeFetchedUnusable, `there is no kind "lamda"`},
	} {
		t.Run(name, func(t *testing.T) {
			m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/house-rules.yaml": rulesYAML, "rdk/mailer.yaml": mailerYAML})
			served := map[string]string{"https://mail.example/openapi.json": document("1", letters)}
			if c.archive != "" {
				served[rulesAt] = c.archive
			}
			_, err := Run(t.Context(), m, serving(served), nil)
			ds := problems(t, err)
			got := summaries(ds)
			if len(ds) == 0 || ds[0].Code != c.code || ds[0].File != "house-rules.yaml" || !strings.Contains(got, c.says) || strings.Contains(got, "\x1b") {
				t.Errorf("%q does not say %q", got, c.says)
			}
			if len(copies(m)) > 0 {
				t.Errorf("it wrote %q", copies(m))
			}
		})
	}
}

// A small archive can come to a great deal.
func TestAnArchiveThatUnpacksToTooMuch(t *testing.T) {
	if testing.Short() {
		t.Skip("it unpacks 256 MiB")
	}
	var b bytes.Buffer
	z, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	w := tar.NewWriter(z)
	const size = maxUnpacked + 1<<20
	if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "x/large", Mode: 0o644, Size: size}); err != nil {
		t.Fatal(err)
	}
	zeros := make([]byte, 1<<20)
	for range size >> 20 {
		_, _ = w.Write(zeros)
	}
	if err := errors.Join(w.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := unpack(b.Bytes(), contents["external-policies"]); err == nil || !strings.Contains(err.Error(), "more than 256 MiB") {
		t.Error(err)
	}
}

func TestCheckSharedPolicies(t *testing.T) {
	other := strings.Replace(functions, "365", "731", 1)
	for name, c := range map[string]struct {
		now             string
		errors, warning string
	}{
		"the same":              {now: policies(t, oneCommit, map[string]string{"functions.yaml": functions})},
		"another commit":        {now: policies(t, twoCommit, map[string]string{"functions.yaml": functions}), warning: "is of another commit than the one that was copied, with the same policies"},
		"another value":         {now: policies(t, twoCommit, map[string]string{"functions.yaml": other}), errors: "functions.yaml is not the same"},
		"a file more":           {now: policies(t, twoCommit, map[string]string{"functions.yaml": functions, "x.yaml": other}), errors: "x.yaml is there, and was not copied"},
		"a file less":           {now: policies(t, twoCommit, map[string]string{"x.yaml": functions}), errors: "functions.yaml is not there any more"},
		"what no source has":    {now: policies(t, twoCommit, map[string]string{"functions.yaml": functions, "x.md": ""}), errors: "rdk/x.md is not a policy"},
		"it cannot be read":     {warning: "rdk-fetched/house-rules/ was not compared with https://github.com/acme/rdk-policies at v1.2.0: the status is 404"},
		"a page, in its place":  {now: "<html>", warning: "not a whole archive"},
		"nothing in it, at all": {now: policies(t, twoCommit, nil), errors: "there is no policy"},
	} {
		t.Run(name, func(t *testing.T) {
			m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/house-rules.yaml": rulesYAML})
			served := map[string]string{rulesAt: policies(t, oneCommit, map[string]string{"functions.yaml": functions})}
			if _, err := Run(t.Context(), m, serving(served), nil); err != nil {
				t.Fatal(err)
			}
			before := maps.Clone(m.Files())
			if served[rulesAt] = c.now; c.now == "" {
				delete(served, rulesAt)
			}
			report, err := Check(t.Context(), m, serving(served), nil)
			ds := problems(t, err)
			if got := summaries(ds); (c.errors == "") != (got == "") || !strings.Contains(got, c.errors) || got != "" && ds[0].Code != diag.CodeFetchChanged {
				t.Errorf("errors: %s", got)
			}
			if got := summaries(report.Warnings); (c.warning == "") != (got == "") || !strings.Contains(got, c.warning) {
				t.Errorf("warnings: %s", got)
			}
			if !maps.EqualFunc(before, m.Files(), slices.Equal) {
				t.Error("it wrote something")
			}
			if name == "the same" && !strings.Contains(report.Done.Summary, "of 1 copy, 1 the same") {
				t.Error(report.Done.Summary)
			}
		})
	}
	// The copies are read as rdk apply does, so one that somebody edited is an error without the network.
	m := repo(t, map[string]string{"rdk/config.yaml": configYAML, "rdk/house-rules.yaml": rulesYAML})
	served := serving(map[string]string{rulesAt: policies(t, oneCommit, map[string]string{"functions.yaml": functions})})
	if _, err := Run(t.Context(), m, served, nil); err != nil {
		t.Fatal(err)
	}
	m.Files()[rulesCopy] = []byte(other)
	_, err := Check(t.Context(), m, served, nil)
	if ds := problems(t, err); len(ds) != 1 || ds[0].Code != diag.CodeFetchedEdited {
		t.Errorf("%s", summaries(ds))
	}
	if report, err := Run(t.Context(), m, served, nil); err != nil || string(m.Files()[rulesCopy]) != functions || !strings.Contains(summaries(report.Files), "log_retention_days.prod is 365, and was 731") {
		t.Errorf("%v, %s", err, summaries(report.Files))
	}
}
