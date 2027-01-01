package classification

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

type m = map[string]any

func data(name string, blocks m) parse.Definition {
	return parse.Definition{Kind: policy.DataClassification, Name: name, File: name + ".yaml", Attrs: blocks}
}

func classes(names ...string) m {
	out := m{}
	for _, n := range names {
		out[n] = m{"description": "What " + n + " is", "regions": "anywhere"}
	}
	return m{"classifications": out}
}

func resource(kind, name, class string) parse.Definition {
	attrs := m{"name": name}
	if class != "" {
		attrs["data_classification"] = class
	}
	return parse.Definition{Kind: kind, Name: name, File: name + ".yaml", Attrs: attrs}
}

func exception(resource, level string) m {
	return m{"resource": resource, "finding": "not_classified", "level": level, "reason": "Only made-up data is here"}
}

// said is each diagnostic as its code, whether it is a warning, its file and its field.
func said(ds []diag.Diagnostic) []string {
	var out []string
	for _, d := range ds {
		level := "error"
		if d.IsWarning() {
			level = "warning"
		}
		out = append(out, strings.Join([]string{d.Code, level, d.File, d.Field}, " "))
	}
	return out
}

func TestAProjectWithoutClassificationsHearsNothing(t *testing.T) {
	table, ds := Resolve([]parse.Definition{resource("s3-bucket", "files", ""), resource("schedule", "nightly", "")})
	if len(ds) > 0 || table.Any() || table.Of("files") != "rdk:none" {
		t.Errorf("%v, %v", table, ds)
	}
}

func TestSeveralFilesAddUp(t *testing.T) {
	table, ds := Resolve([]parse.Definition{
		{Kind: "config", Name: "files", File: "config.yaml"},
		data("one", classes("internal")), data("two", classes("protected")),
		resource("s3-bucket", "files", "protected"), resource("lambda", "api", "internal"), resource("schedule", "nightly", ""),
	})
	if len(ds) > 0 {
		t.Fatal(said(ds))
	}
	if got := table.Classes(); !reflect.DeepEqual(got, []Class{{Name: "internal", Description: "What internal is", File: "one.yaml", Regions: "anywhere"}, {Name: "protected", Description: "What protected is", File: "two.yaml", Regions: "anywhere"}}) {
		t.Errorf("%v", got)
	}
	for name, want := range map[string]string{"files": "protected", "api": "internal", "nightly": "rdk:none", "what": "rdk:none"} {
		if got := table.Of(name); got != want {
			t.Errorf("%s is %s, want %s", name, got, want)
		}
	}
	var names []string
	for _, r := range table.Resources() {
		names = append(names, r.Name)
	}
	if !slices.Equal(names, []string{"api", "files"}) {
		t.Errorf("%v", names)
	}
}

func TestMistakes(t *testing.T) {
	bucket := resource("s3-bucket", "files", "protected")
	for name, tc := range map[string]struct {
		defs []parse.Definition
		want string
		says []string // in the summary or the hint
	}{
		"an unknown name": {[]parse.Definition{data("one", classes("internal", "protected")), resource("s3-bucket", "files", "protectd")},
			"policy-entry-unknown error files.yaml data_classification", []string{`did you mean "protected"?`, "the classifications are internal and protected"}},
		"an unknown name like no other": {[]parse.Definition{data("one", classes("internal")), resource("s3-bucket", "files", "health")},
			"policy-entry-unknown error files.yaml data_classification", []string{"the only classification is internal"}},
		"no classifications": {[]parse.Definition{bucket},
			"policy-entry-unknown error files.yaml data_classification", []string{"the project has no data classifications", "kind: policy/data-classification", "classifications:"}},
		"twice": {[]parse.Definition{data("one", classes("protected")), data("two", classes("protected")), bucket},
			"policy-entry-duplicate error two.yaml classifications.protected", []string{"one.yaml"}},
		"a level of the project in two files": {[]parse.Definition{data("one", classes("protected")), bucket,
			data("two", m{"findings": m{"not_classified": "error"}}), data("three", m{"findings": m{"not_classified": "error"}})},
			"finding-level-duplicate error three.yaml findings.not_classified", []string{"two.yaml"}},
		"a level of a kind in two files": {[]parse.Definition{data("one", classes("protected")), bucket,
			data("two", m{"findings_by_kind": m{"cdn": m{"not_classified": "ignore"}}}), data("three", m{"findings_by_kind": m{"cdn": m{"not_classified": "warning"}}})},
			"finding-level-duplicate error three.yaml findings_by_kind.cdn.not_classified", []string{"two.yaml"}},
		"two exceptions for one resource": {[]parse.Definition{data("one", classes("protected")), resource("s3-bucket", "files", ""),
			data("two", m{"exceptions": []m{exception("files", "ignore"), exception("files", "ignore")}})},
			"finding-level-duplicate error two.yaml exceptions[1]", []string{"exceptions[0]", "files"}},
		"an exception for nothing": {[]parse.Definition{data("one", classes("protected")), bucket, data("two", m{"exceptions": []m{exception("file", "ignore")}})},
			"finding-level-unused error two.yaml exceptions[0]", []string{`there is no resource "file"; did you mean "files"?`}},
		"an exception for the project": {[]parse.Definition{{Kind: "config", Name: "acme", File: "config.yaml"}, data("one", classes("protected")), bucket, data("two", m{"exceptions": []m{exception("acme", "ignore")}})},
			"finding-level-unused error two.yaml exceptions[0]", []string{`there is no resource "acme"`}},
		"an exception for what is classified": {[]parse.Definition{data("one", classes("protected")), bucket, data("two", m{"exceptions": []m{exception("files", "ignore")}})},
			"finding-level-unused error two.yaml exceptions[0]", []string{"has the classification protected"}},
		"an exception for what handles no data": {[]parse.Definition{data("one", classes("protected")), resource("schedule", "nightly", ""), data("two", m{"exceptions": []m{exception("nightly", "ignore")}})},
			"finding-level-unused error two.yaml exceptions[0]", []string{`"schedule", which handles no data`}},
		"a level for no kind": {[]parse.Definition{data("one", classes("protected")), data("two", m{"findings_by_kind": m{"lamda": m{"not_classified": "ignore"}}})},
			"finding-level-unused error two.yaml findings_by_kind.lamda.not_classified", []string{`there is no kind "lamda"; did you mean "lambda"?`}},
		"a level for a kind without data": {[]parse.Definition{data("one", classes("protected")), data("two", m{"findings_by_kind": m{"schedule": m{"not_classified": "ignore"}}})},
			"finding-level-unused error two.yaml findings_by_kind.schedule.not_classified", []string{`the kind "schedule" handles no data`}},
		"a level in a project without classifications": {[]parse.Definition{data("two", m{"findings": m{"not_classified": "ignore"}}), resource("s3-bucket", "files", "")},
			"finding-level-unused error two.yaml findings.not_classified", []string{"the project has no data classifications"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := Resolve(tc.defs)
			if got := said(ds); !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if len(Mistakes(ds)) != 1 {
				t.Error("it is taken for a finding")
			}
			for _, says := range tc.says {
				if !strings.Contains(ds[0].Summary+"\n"+ds[0].Hint, says) {
					t.Errorf("%q does not say %q", ds[0].Summary+"\n"+ds[0].Hint, says)
				}
			}
		})
	}
}

// The narrowest level holds, in each direction, wherever each is set.
func TestTheLevelOfAFinding(t *testing.T) {
	project := func(level string) parse.Definition { return data("a", m{"findings": m{"not_classified": level}}) }
	byKind := func(kind, level string) parse.Definition {
		return data("b", m{"findings_by_kind": m{kind: m{"not_classified": level}}})
	}
	one := func(level string) parse.Definition { return data("c", m{"exceptions": []m{exception("files", level)}}) }
	for name, tc := range map[string]struct {
		levels []parse.Definition
		want   string
	}{
		"by itself":                  {nil, "error"},
		"for the project, a warning": {[]parse.Definition{project("warning")}, "warning"},
		"for the project, nothing":   {[]parse.Definition{project("ignore")}, "ignore"},
		"for the project, an error":  {[]parse.Definition{project("error")}, "error"},
		"for the kind":               {[]parse.Definition{byKind("s3-bucket", "warning")}, "warning"},
		"for another kind":           {[]parse.Definition{byKind("lambda", "warning")}, "error"},
		"the kind over the project":  {[]parse.Definition{byKind("s3-bucket", "error"), project("ignore")}, "error"},
		"another kind's":             {[]parse.Definition{project("warning"), byKind("lambda", "ignore")}, "warning"},
		"one resource":               {[]parse.Definition{one("ignore")}, "ignore"},
		"one resource over both":     {[]parse.Definition{one("error"), byKind("s3-bucket", "ignore"), project("warning")}, "error"},
		"all in one file": {[]parse.Definition{data("a", m{"exceptions": []m{exception("files", "warning")},
			"findings": m{"not_classified": "ignore"}, "findings_by_kind": m{"s3-bucket": m{"not_classified": "ignore"}}})}, "warning"},
	} {
		t.Run(name, func(t *testing.T) {
			table, ds := Resolve(append([]parse.Definition{data("one", classes("protected")), resource("s3-bucket", "files", "")}, tc.levels...))
			want := []string{"not-classified " + tc.want + " files.yaml data_classification"}
			if tc.want == "ignore" {
				want = nil
			}
			if got := said(ds); !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
			if len(Mistakes(ds)) > 0 {
				t.Error("it is taken for a mistake")
			}
			// Whatever the level, the table still has it as one with none.
			if r := table.Resources()[0]; r.Class != "" || r.Level.Level != tc.want || table.Of("files") != "rdk:none" {
				t.Errorf("%+v", r)
			}
		})
	}
}

func TestWhichLevelsAreLoosened(t *testing.T) {
	table, _ := Resolve([]parse.Definition{data("one", classes("protected")), resource("s3-bucket", "files", ""),
		data("two", m{"exceptions": []m{exception("files", "ignore")}, "findings": m{"not_classified": "error"},
			"findings_by_kind": m{"queue": m{"not_classified": "warning"}, "cdn": m{"not_classified": "ignore"}}})})
	var got []string
	for _, l := range table.Levels() {
		if l.Loosened() {
			got = append(got, l.Kind+l.Resource)
		}
	}
	if !slices.Equal(got, []string{"cdn", "queue", "files"}) || len(table.Levels()) != 4 {
		t.Errorf("%v of %+v", got, table.Levels())
	}
}

// A finding that a policy can name has a code whose level the project chooses, and the other way round.
func TestEveryFindingHasACodeWithALevel(t *testing.T) {
	for _, f := range policy.Findings {
		if code := strings.ReplaceAll(f.Name, "_", "-"); !diag.Known(code) || !diag.HasLevel(code) {
			t.Errorf("%s: %s is no code with a level", f.Name, code)
		}
		if severity(f.Default) < 1 {
			t.Errorf("%s: the default is %q, which nobody would see", f.Name, f.Default)
		}
	}
}
