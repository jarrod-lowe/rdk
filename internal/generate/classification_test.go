package generate

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func classified(d parse.Definition, class string) parse.Definition {
	d.Attrs["data_classification"] = class
	return d
}

func classesFor(t *testing.T, defs ...parse.Definition) classification.Table {
	t.Helper()
	classes, ds := classification.Resolve(defs)
	if wrong := classification.Mistakes(ds); len(wrong) > 0 {
		t.Fatal(wrong)
	}
	return classes
}

func policyDef(name string, attrs map[string]any) parse.Definition {
	return parse.Definition{Kind: "policy/data-classification", Name: name, File: name + ".yaml", Attrs: attrs}
}

func TestReadmeSaysTheClassifications(t *testing.T) {
	ours := policyDef("our-data", map[string]any{"classifications": map[string]any{
		"protected": map[string]any{"description": "Mail, <b>and</b>\n# more"}, "internal": map[string]any{"description": "Counts"}}})
	levels := policyDef("our-levels", map[string]any{
		"findings":         map[string]any{"not_classified": "warning"},
		"findings_by_kind": map[string]any{"cdn": map[string]any{"not_classified": "ignore"}, "secret": map[string]any{"not_classified": "error"}},
		"exceptions": []map[string]any{{"resource": "scratch", "finding": "not_classified", "level": "ignore",
			"reason": "Only [made-up](https://example.com) data"}},
	})
	got := classificationSection(classesFor(t, ours, levels, classified(bucketDef("files"), "protected"), bucketDef("scratch"), bucketDef("old")))
	for _, want := range []string{
		"\n## Data classifications\n",
		"The goal is to stop people from leaking data by accident. It is not a guarantee against a determined bad actor.",
		"- `internal`: Counts\n- `protected`: Mail, \\<b\\>and\\</b\\>\\n# more\n",
		"prepared to handle:\n\n- `files` (s3-bucket): `protected`\n",
		"have no classification:\n\n- `old` (s3-bucket)\n- `scratch` (s3-bucket)\n",
		"than rdk is by itself:\n\n- In the whole project, `not_classified` is only a warning\n- For cdn, `not_classified` is ignored\n",
		"- `scratch`, `not_classified` is ignored. Reason: Only \\[made-up\\](https://example.com) data\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the README has no %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "For secret") {
		t.Errorf("a level that is as strict as rdk's own is not loosened:\n%s", got)
	}

	strict := classificationSection(classesFor(t, ours, classified(bucketDef("files"), "protected")))
	for _, no := range []string{"less strict", "Exceptions", "have no classification"} {
		if strings.Contains(strict, no) {
			t.Errorf("%q, and there is none:\n%s", no, strict)
		}
	}
	if none := classificationSection(classesFor(t, bucketDef("files"))); none != "" {
		t.Errorf("a project with no classifications has %q", none)
	}
}

// What is from another repository says so, and which of its levels the project's own replace.
func TestReadmeSaysWhichClassificationsAreShared(t *testing.T) {
	shared := func(name string, attrs map[string]any) parse.Definition {
		d := policyDef(name, attrs)
		d.File, d.From = "rdk-fetched/house/"+d.File, parse.Source{Name: "house", Version: "v1.2.0"}
		return d
	}
	house := parse.Definition{Kind: "external-policies", Name: "house", File: "house.yaml", Attrs: map[string]any{"name": "house"}, Shared: []parse.Definition{
		shared("data", map[string]any{"classifications": map[string]any{"protected": map[string]any{"description": "Mail"}}}),
		shared("levels", map[string]any{"findings": map[string]any{"not_classified": "warning"},
			"findings_by_kind": map[string]any{"cdn": map[string]any{"not_classified": "ignore"}, "secret": map[string]any{"not_classified": "warning"}, "queue": map[string]any{"not_classified": "error"}}}),
	}}
	ours := policyDef("ours", map[string]any{"classifications": map[string]any{"internal": map[string]any{"description": "Counts"}},
		"findings_by_kind": map[string]any{"secret": map[string]any{"not_classified": "error"}}})
	got := classificationSection(classesFor(t, house, ours, classified(bucketDef("files"), "protected")))
	for _, want := range []string{
		"- `internal`: Counts\n- `protected`: Mail (shared, from `rdk-fetched/house/data.yaml`)\n",
		"than rdk is by itself:\n\n- In the whole project, `not_classified` is only a warning (shared, from `rdk-fetched/house/levels.yaml`)\n- For cdn, `not_classified` is ignored (shared, from `rdk-fetched/house/levels.yaml`)\n\n",
		"sets another:\n\n- `not_classified` for secret: `error` from `rdk/ours.yaml`, in place of `warning` from `rdk-fetched/house/levels.yaml`\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the README has no %q:\n%s", want, got)
		}
	}
}

// A module gets the input only if it has it, and only in a project with classifications.
func TestTheClassificationGoesToTheModules(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()},
		classified(bucketDef("files"), "protected"), bucketDef("scratch"),
		{Kind: "schedule", Name: "nightly", File: "nightly.yaml", Attrs: map[string]any{"name": "nightly", "description": "d"}},
	}
	ours := policyDef("our-data", map[string]any{"classifications": map[string]any{"protected": map[string]any{"description": "Mail"}}})
	for name, want := range map[string]string{"files": "protected", "scratch": "rdk:none", "nightly": "rdk:none"} {
		d := defs[1+map[string]int{"files": 0, "scratch": 1, "nightly": 2}[name]]
		m, _, err := module(d)
		if err != nil {
			t.Fatal(err)
		}
		classes := classesFor(t, append(defs, ours)...)
		if got := classificationInput(classes, moduleFS(m), classes.Of(name)); len(got) != 1 || got["classification"] != want {
			t.Errorf("%s gets %v, want %s", name, got, want)
		}
		if got := classificationInput(classification.Table{}, moduleFS(m), "rdk:none"); got != nil {
			t.Errorf("%s gets %v in a project with no classifications", name, got)
		}
	}
	zone, _, err := module(parse.Definition{Kind: "dns-zone"})
	if err != nil {
		t.Fatal(err)
	}
	if got := classificationInput(classesFor(t, ours), moduleFS(zone), "rdk:none"); got != nil {
		t.Errorf("a module that has nothing to tag gets %v", got)
	}
}
