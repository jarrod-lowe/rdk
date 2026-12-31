package apply

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/sharedpolicies"
)

const (
	rulesYAML   = "kind: external-policies\nname: house-rules\ndescription: What we *share*\nrepository: https://github.com/acme/rdk-policies\nversion: v1.2.0\n"
	rulesCopy   = "rdk-fetched/house-rules/functions.yaml"
	rulesRecord = "rdk-fetched/house-rules/record.json"
	rulesText   = "kind: policy/lambda\nname: functions\ndescription: d\nsizes:\n  large: { memory_mb: { default: 384, prod: 512 } }\ndefaults:\n  log_retention_days: { default: 30, prod: 365 }\n"
)

// recordOf is what rdk fetch writes beside the copies in rdk-fetched/<name>/.
func recordOf(files map[string]string, name, repository, version string) string {
	copies := map[string][]byte{}
	for file, text := range files {
		if base, ok := strings.CutPrefix(file, schema.FetchedPath(name, "")+"/"); ok {
			copies[base] = []byte(text)
		}
	}
	return string(sharedpolicies.NewRecord(externalpolicies.Source{URL: repository, Version: version}, strings.Repeat("1", 40), copies).Bytes())
}

// sharedFiles is a function that asks for a size of a shared policy, with changes.
func sharedFiles(change map[string]string) map[string]string {
	files := map[string]string{
		"go.mod": "module example.com/client\n\ngo 1.26\n", "rdk/config.yaml": "kind: config\nname: client\n",
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"), "rdk/prod.yaml": envYAML("prod", "prod", "workloads-prod"),
		"rdk/house-rules.yaml": rulesYAML, rulesCopy: rulesText,
		"rdk/post.yaml": "kind: lambda\nname: post\ndescription: d\ninput: { type: In }\noutput: { type: Out }\nsize_policy: large\n",
	}
	files[rulesRecord] = recordOf(files, "house-rules", "https://github.com/acme/rdk-policies", "v1.2.0")
	maps.Copy(files, change)
	maps.DeleteFunc(files, func(_, text string) bool { return text == "" })
	return files
}

func TestApplyWithSharedPolicies(t *testing.T) {
	m := repoOf(t, sharedFiles(map[string]string{
		// A policy of the repository's own can have the name of a shared one.
		"rdk/functions.yaml":               "kind: policy/lambda\nname: functions\ndescription: d\ndefaults: { log_retention_days: { default: 7 } }\n",
		"rdk-fetched/house-rules/new.yaml": "not in the record",
	}))
	before := maps.Clone(m.Files())
	res, err := Run(m, "test")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(m.Files()["rdk-managed/terraform/environments/prod.tfvars.json"]); !strings.Contains(got, "512") {
		t.Errorf("prod has no shared size: %s", got)
	}
	readme := string(m.Files()["rdk-managed/README.md"])
	for _, want := range []string{
		"## Shared policies", "- `house-rules`: What we \\*share\\*\n  - Version `v1.2.0` of `https://github.com/acme/rdk-policies`\n  - Policy `house-rules/functions` (`" + rulesCopy + "`)\n",
		"- `log_retention_days` of `policy/lambda`, where the type is `prod`: `7` from `rdk/functions.yaml`, in place of `365` from `" + rulesCopy + "`\n",
		"512 in `prod` (size `large`, from `" + rulesCopy + "`)", "(a default, from `rdk/functions.yaml`)",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README has no %q", want)
		}
	}
	if got := string(m.Files()["rdk-managed/pipeline/environments.json"]); !strings.Contains(got, `"fetched"`) || !strings.Contains(got, `"house-rules"`) {
		t.Errorf("the check of a pull request does not look: %s", got)
	}
	if i := slices.IndexFunc(res.Warnings, func(w diag.Diagnostic) bool { return w.Code == diag.CodeFetchedUnwanted }); i < 0 || res.Warnings[i].File != "rdk-fetched/house-rules/new.yaml" {
		t.Errorf("%+v", res.Warnings)
	}
	for name, text := range m.Files() {
		if strings.HasPrefix(name, "rdk-fetched/") && string(before[name]) != string(text) {
			t.Errorf("apply wrote %s", name)
		}
	}
}

func TestApplyRefusesCopiesThatAreNotAsRecorded(t *testing.T) {
	const repository = "https://github.com/acme/rdk-policies"
	record := func(text, version string) string {
		return recordOf(map[string]string{rulesCopy: text}, "house-rules", repository, version)
	}
	newer := strings.Replace(rulesText, "log_retention_days", "colour", 1)
	clash := "kind: policy/lambda\nname: other\ndescription: d\nsizes: { large: { memory_mb: { default: 1024 } } }\n"
	for name, c := range map[string]struct {
		change     map[string]string
		code, says string
	}{
		"never fetched":        {map[string]string{rulesCopy: "", rulesRecord: ""}, diag.CodeFetchedMissing, "run rdk fetch house-rules"},
		"no record":            {map[string]string{rulesRecord: ""}, diag.CodeFetchedMissing, rulesRecord},
		"no copy":              {map[string]string{rulesCopy: ""}, diag.CodeFetchedMissing, rulesCopy},
		"another version":      {map[string]string{"rdk/house-rules.yaml": strings.Replace(rulesYAML, "v1.2.0", "v1.3.0", 1)}, diag.CodeFetchedOtherVersion, "are of https://github.com/acme/rdk-policies at v1.2.0, and the definition asks for https://github.com/acme/rdk-policies at v1.3.0"},
		"another repository":   {map[string]string{"rdk/house-rules.yaml": strings.Replace(rulesYAML, "acme/", "other/", 1)}, diag.CodeFetchedOtherVersion, "asks for https://github.com/other/rdk-policies at v1.2.0"},
		"a copy that changed":  {map[string]string{rulesCopy: rulesText + "# mine\n"}, diag.CodeFetchedEdited, rulesCopy},
		"no JSON":              {map[string]string{rulesRecord: "{\x1b"}, diag.CodeFetchedUnusable, "cannot read " + rulesRecord},
		"a record of nothing":  {map[string]string{rulesRecord: "{}"}, diag.CodeFetchedUnusable, "names no copies"},
		"a name that is a way": {map[string]string{rulesRecord: strings.Replace(record(rulesText, "v1.2.0"), "functions.yaml", "../../rdk/dev.yaml", 1)}, diag.CodeFetchedUnusable, "which no copy is called"},
		"for a newer rdk":      {map[string]string{rulesCopy: newer, rulesRecord: record(newer, "v1.2.0")}, diag.CodeFetchedUnusable, "If it is older, upgrade it"},
		"the same size":        {map[string]string{"rdk/other.yaml": clash}, diag.CodeSizeDuplicate, "house-rules/functions v1.2.0 at " + rulesCopy},
	} {
		t.Run(name, func(t *testing.T) {
			m := repoOf(t, sharedFiles(c.change))
			_, err := Run(m, "test")
			wantCodes(t, err, c.code)
			if d := diagOf(t, err); !strings.Contains(d.File+d.Summary+d.Hint, c.says) || strings.Contains(d.Summary+d.Hint, "\x1b") {
				t.Errorf("%+v does not say %q", d, c.says)
			}
			if _, managed := m.Files()["rdk-managed/README.md"]; managed {
				t.Error("it wrote something")
			}
		})
	}
	// Git can check a file out with other line endings, which is no edit.
	if _, err := Run(repoOf(t, sharedFiles(map[string]string{rulesCopy: strings.ReplaceAll(rulesText, "\n", "\r\n")})), "test"); err != nil {
		t.Error(err)
	}
}
