package generate

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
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
		"protected": map[string]any{"description": "Mail, <b>and</b>\n# more", "regions": []string{"ap-southeast-2", "ap-southeast-4"}, "minimum_tls": "1.2", "encryption": "aws-key", "maximum_log_retention_days": 30}, "internal": map[string]any{"description": "Counts", "regions": "anywhere"}}})
	levels := policyDef("our-levels", map[string]any{
		"findings":         map[string]any{"not_classified": "warning"},
		"findings_by_kind": map[string]any{"cdn": map[string]any{"not_classified": "ignore"}, "secret": map[string]any{"not_classified": "error"}},
		"exceptions": []map[string]any{{"resource": "scratch", "finding": "not_classified", "level": "ignore",
			"reason": "Only [made-up](https://example.com) data"}},
	})
	defs := []parse.Definition{classified(bucketDef("files"), "protected"), bucketDef("scratch"), bucketDef("old")}
	got := classificationSection(classesFor(t, ours, levels, defs[0], defs[1], defs[2]), defs)
	for _, want := range []string{
		"\n## Data classifications\n",
		"The goal is to stop people from leaking data by accident. It is not a guarantee against a determined bad actor.",
		"- `internal`: Counts (anywhere)\n- `protected`: Mail, \\<b\\>and\\</b\\>\\n# more (only in `ap-southeast-2` and `ap-southeast-4`; encrypted with at least `aws-key`; TLS 1.2 or newer; logs for 30 days at most)\n",
		"prepared to handle, and where that is:\n\n- `files` (s3-bucket): `protected`, in the environment's Region\n",
		"have no classification:\n\n- `old` (s3-bucket): in the environment's Region\n- `scratch` (s3-bucket): in the environment's Region\n",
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

	strict := classificationSection(classesFor(t, ours, classified(bucketDef("files"), "protected")), nil)
	for _, no := range []string{"less strict", "that a person gave it", "Exceptions", "have no classification"} {
		if strings.Contains(strict, no) {
			t.Errorf("%q, and there is none:\n%s", no, strict)
		}
	}
	if none := classificationSection(classesFor(t, bucketDef("files")), nil); none != "" {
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
		shared("data", map[string]any{"classifications": map[string]any{"protected": map[string]any{"description": "Mail", "regions": "anywhere"}}}),
		shared("levels", map[string]any{"findings": map[string]any{"not_classified": "warning"},
			"findings_by_kind": map[string]any{"cdn": map[string]any{"not_classified": "ignore"}, "secret": map[string]any{"not_classified": "warning"}, "queue": map[string]any{"not_classified": "error"}}}),
	}}
	ours := policyDef("ours", map[string]any{"classifications": map[string]any{"internal": map[string]any{"description": "Counts", "regions": "anywhere"}},
		"findings_by_kind": map[string]any{"secret": map[string]any{"not_classified": "error"}}})
	got := classificationSection(classesFor(t, house, ours, classified(bucketDef("files"), "protected")), nil)
	for _, want := range []string{
		"- `internal`: Counts (anywhere)\n- `protected`: Mail (shared, from `rdk-fetched/house/data.yaml`) (anywhere)\n",
		"than rdk is by itself:\n\n- In the whole project, `not_classified` is only a warning (shared, from `rdk-fetched/house/levels.yaml`)\n- For cdn, `not_classified` is ignored (shared, from `rdk-fetched/house/levels.yaml`)\n\n",
		"sets another:\n\n- `not_classified` for secret: `error` from `rdk/ours.yaml`, in place of `warning` from `rdk-fetched/house/levels.yaml`\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the README has no %q:\n%s", want, got)
		}
	}
}

// What a policy/schemas says of places without a schema is in the README, and nothing is without one.
func TestReadmeSaysHowBadItIsToNameNoSchema(t *testing.T) {
	levels := func(name string, attrs map[string]any) parse.Definition {
		return parse.Definition{Kind: "policy/schemas", Name: name, File: name + ".yaml", Attrs: attrs}
	}
	section := func(defs ...parse.Definition) string {
		t.Helper()
		rules, ds := classification.ResolveSchemaRules(defs)
		if len(ds) > 0 {
			t.Fatal(ds)
		}
		return schemaRulesSection(rules)
	}
	if none := section(bucketDef("files"), levels("empty", map[string]any{})); none != "" {
		t.Errorf("a project that says nothing of it has %q", none)
	}
	shared := levels("levels", map[string]any{"findings": map[string]any{"no_schema": "error"}})
	shared.File, shared.From = "rdk-fetched/house/levels.yaml", parse.Source{Name: "house", Version: "v1.2.0"}
	house := parse.Definition{Kind: "external-policies", Name: "house", File: "house.yaml", Attrs: map[string]any{"name": "house"}, Shared: []parse.Definition{shared}}
	ours := levels("ours", map[string]any{"findings_by_kind": map[string]any{"queue": map[string]any{"no_schema": "warning"}},
		"exceptions": []map[string]any{{"resource": "files", "finding": "no_schema", "level": "ignore", "reason": "See [it](https://example.com)"}}})
	got := section(house, ours, parse.Definition{Kind: "queue", Name: "files", File: "files.yaml", Attrs: map[string]any{}})
	for _, want := range []string{
		"\n## Places without a schema\n",
		"- In the whole project, `no_schema` is an error (shared, from `rdk-fetched/house/levels.yaml`)\n",
		"- For queue, `no_schema` is only a warning\n",
		"- `files`, `no_schema` is ignored. Reason: See \\[it\\](https://example.com)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the README has no %q:\n%s", want, got)
		}
	}
	got = section(house, levels("ours", map[string]any{"findings": map[string]any{"no_schema": "warning"}}))
	if want := "sets another:\n\n- `no_schema` in the whole project: `warning` from `rdk/ours.yaml`, in place of `error` from `rdk-fetched/house/levels.yaml`\n"; !strings.Contains(got, want) {
		t.Errorf("the README has no %q:\n%s", want, got)
	}
}

// A module gets the input only if it has it, and only in a project with classifications.
func TestTheClassificationGoesToTheModules(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()},
		classified(bucketDef("files"), "protected"), bucketDef("scratch"),
		{Kind: "schedule", Name: "nightly", File: "nightly.yaml", Attrs: map[string]any{"name": "nightly", "description": "d"}},
	}
	ours := policyDef("our-data", map[string]any{"classifications": map[string]any{"protected": map[string]any{"description": "Mail", "regions": "anywhere"}}})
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

func TestReadmeSaysWhatIsLoweredAndWhy(t *testing.T) {
	ours := policyDef("our-data", map[string]any{"classifications": map[string]any{
		"public":    map[string]any{"description": "Anyone may see it", "may_be_public": true, "regions": "anywhere", "can_become": []string{"internal"}},
		"internal":  map[string]any{"description": "Counts", "regions": "anywhere", "can_become": []string{"protected", "health"}},
		"protected": map[string]any{"description": "Mail", "regions": "anywhere"}, "health": map[string]any{"description": "Illnesses", "regions": "anywhere"}}})
	from := func(class, reason string, lowered ...string) *schema.DataStatement {
		return &schema.DataStatement{Class: class, Reason: reason, LoweredFrom: lowered}
	}
	api := classified(lambdaDef("api", "In", "Out"), "protected")
	api.Connections = []parse.Connection{{Target: "files", Stated: from("internal", "Only *made-up* names", "protected")}, {Target: "store", Stated: from("health", "")}, {Target: "plain"}}
	api.Output = from("public", "Names are removed first", "health", "protected")
	defs := []parse.Definition{ours, api}
	got := classificationSection(classesFor(t, defs...), defs)
	for _, want := range []string{
		"- `internal`: Counts (anywhere; can become `protected` and `health`)\n",
		"- `protected`: Mail (anywhere)\n",
		"- `public`: Anyone may see it (anywhere; can become `internal`; may be public)\n",
		"prepared to handle:\n\n- Between `api` and `files`: `internal`, lowered from `protected`. Reason: Only \\*made-up\\* names\n" +
			"- Between `api` and `store`: `health`\n- The result of `api`: `public`, lowered from `health` and `protected`. Reason: Names are removed first\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the README does not say %q:\n%s", want, got)
		}
	}
	if call := statementText(classification.Statement{DataStatement: *from("public", ""), Definition: "core", To: "clients", What: "the call getClient"}); call != "Between `core` and `clients`, the call getClient: `public`" {
		t.Error(call)
	}
}
