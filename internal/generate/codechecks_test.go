package generate

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// A repository runs only the checks that its kinds ask for, whatever the order of its
// definitions and however many there are.
func TestCodeChecksAreTheUnionOfWhatTheKindsAskFor(t *testing.T) {
	config, env := parse.Definition{Kind: "config"}, parse.Definition{Kind: "environment"}
	bucket, fn := parse.Definition{Kind: "s3-bucket"}, parse.Definition{Kind: "lambda"}
	module := parse.Definition{Kind: "terraform"}
	every := []codecheck.Name{codecheck.Markdown, codecheck.Secrets}
	project := append(slices.Clone(every), codecheck.Shell, codecheck.Workflows)
	withGo := append([]codecheck.Name{codecheck.GoLint, codecheck.GoTest, codecheck.GoVuln}, project...)
	for name, tt := range map[string]struct {
		defs []parse.Definition
		want []codecheck.Name
	}{
		"no kind that has any":       {[]parse.Definition{bucket}, []codecheck.Name{}},
		"no environment":             {[]parse.Definition{config, bucket}, every},
		"an environment":             {[]parse.Definition{config, env, bucket}, project},
		"a lambda":                   {[]parse.Definition{config, env, bucket, fn}, withGo},
		"two, in front":              {[]parse.Definition{fn, fn, config, env}, withGo},
		"a Terraform module":         {[]parse.Definition{config, env, module}, codecheck.Union(project, []codecheck.Name{codecheck.Terraform})},
		"everything that rdk checks": {[]parse.Definition{config, env, bucket, module, fn}, codecheck.Union(withGo, []codecheck.Name{codecheck.Terraform})},
	} {
		if got := codeChecks(tt.defs); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", name, got, tt.want)
		}
	}
}

func TestCodeChecksAreInTheGeneratedListAndTheReadme(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()},
		envDef("dev", "dev"),
	}
	var table naming.Table
	rdkNames(&table, "dev")
	got := readmeFor(t, defs, table)
	i := strings.Index(got, "\n## Code checks\n")
	if i < 0 {
		t.Fatalf("no Code checks section:\n%s", got)
	}
	section, _, _ := strings.Cut(got[i+1:], "\n## ")
	for _, want := range []string{"`rdk-managed/pipeline/code-checks.sh`", "`hook-check`", "`hooks/check`", "`rdk-managed/pipeline/checks.json`", "`jq`", "nothing is deployed"} {
		if !strings.Contains(section, want) {
			t.Errorf("the section lacks %q:\n%s", want, section)
		}
	}
	if strings.Contains(section, "`go-test`") {
		t.Errorf("the section names a check that this repository does not have:\n%s", section)
	}
	if none := buildReadme(t, false); strings.Contains(none, "## Code checks") {
		t.Error("a repository with no environment has a Code checks section")
	}
	// Every check is described, so that a new one cannot be left out.
	for _, n := range codecheck.All() {
		if checkDescriptions[n] == "" {
			t.Errorf("the README does not describe the check %s", n)
		}
	}
	for n := range checkDescriptions {
		if !slices.Contains(codecheck.All(), n) {
			t.Errorf("the README describes %s, which is not a check", n)
		}
	}
	with := checksSection(environmentsOf(defs), []codecheck.Name{codecheck.GoTest}, "")
	if !strings.Contains(with, "- `go-test`: ") {
		t.Errorf("the section does not name go-test:\n%s", with)
	}
	source := func(kind string) parse.Definition {
		return parse.Definition{Kind: kind, Name: kind, Attrs: map[string]any{"repository": "https://github.com/acme/x", "version": "v1.0.0"}}
	}
	for want, from := range map[string][]parse.Definition{"": nil, "schemas": {source("external-schemas")}, "policies and schemas": {source("external-schemas"), source("external-policies")}} {
		if got := sharedKinds(from); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		if text := checksSection(environmentsOf(defs), nil, want); strings.Contains(text, "for the shared "+want+": it keeps") != (want != "") {
			t.Errorf("the README says otherwise of %q:\n%s", want, text)
		}
	}
	b, err := json.Marshal(codeChecks(nil))
	if err != nil || string(b) != "[]" {
		t.Errorf("no checks are %s, want []: %v", b, err)
	}
}

// Only apps with a bucket are published, and the scripts' list does not follow the files' order.
func TestThePublishedApps(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "typescript", Name: "web", Attrs: map[string]any{"name": "web", "bucket": "web-files", "keep_old_files_days": 7}},
		{Kind: "typescript", Name: "tool", Attrs: map[string]any{"name": "tool"}},
		{Kind: "s3-bucket", Name: "web-files", Attrs: map[string]any{"name": "web-files"}},
		{Kind: "typescript", Name: "admin", Attrs: map[string]any{"name": "admin", "bucket": "admin-files"}},
	}
	b, err := json.Marshal(publishedApps(defs))
	if want := `[{"name":"admin","bucket":"admin-files","keep_old_files_days":30},{"name":"web","bucket":"web-files","keep_old_files_days":7}]`; err != nil || string(b) != want {
		t.Errorf("%v: %s, want %s", err, b, want)
	}
	if got := publishedApps(defs[1:3]); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// The README says where an app goes, and only an app with a bucket has a command to publish it.
func TestTheReadmeOfAPublishedApp(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()},
		envDef("dev", "dev"),
		{Kind: "typescript", Name: "tool", File: "tool.yaml", Attrs: map[string]any{"name": "tool", "description": "A tool"}},
	}
	var table naming.Table
	rdkNames(&table, "dev")
	got := readmeFor(t, defs, table)
	if !strings.Contains(got, "of the definition `tool`, which is not published") || strings.Contains(got, "publish.sh") {
		t.Errorf("an app without a bucket:\n%s", got)
	}
	published := []schema.PublishedApp{{Name: "web", Bucket: "files", KeepOldFilesDays: 7}}
	apps := typeScriptSection(environmentsOf(defs), []codecheck.TypeScriptApp{{Name: "tool"}, {Name: "web"}}, published)
	for _, want := range []string{"`web`, published to the bucket `files`. `keep_old_files_days` is 7\n", "`tool`, which is not published", "revert its commit in a pull request", "find out what they are"} {
		if !strings.Contains(apps, want) {
			t.Errorf("the section lacks %q:\n%s", want, apps)
		}
	}
	if by := deploySection(environmentsOf(defs), nil, nil, false, published, false); !strings.Contains(by, "/typescript.sh\" build\n") || !strings.Contains(by, "/publish.sh\" \"$env\"\n") {
		t.Errorf("deploying by hand:\n%s", by)
	}

	// The settings of an app: only if there is one that has some.
	const byHand = "app-settings.sh \"$env\" \"$settings\" && terraform apply "
	apply := func(p []schema.PublishedApp) string {
		return deploySection(environmentsOf(defs), nil, nil, false, p, false)
	}
	if strings.Contains(apps, "settings.sample.json") || strings.Contains(apply(published), "settings=") {
		t.Error("settings are named, and no app has any")
	}
	published = append(published, schema.PublishedApp{Name: "admin", Bucket: "others", KeepOldFilesDays: 7, Settings: &schema.AppSettings{}})
	apps = typeScriptSection(environmentsOf(defs), []codecheck.TypeScriptApp{{Name: "admin", Settings: true}, {Name: "web"}}, published)
	if !strings.Contains(apps, "which differ between environments: `admin`. ") || !strings.Contains(apps, "Never put a secret there") {
		t.Errorf("the settings of an app:\n%s", apps)
	}
	if by := apply(published); !strings.Contains(by, byHand) || !strings.Contains(by, "\"-var-file=$settings/app_settings.tfvars.json\"\n") || !strings.Contains(by, "/publish.sh\" \"$env\" --settings \"$settings\"\n") {
		t.Errorf("deploying settings by hand:\n%s", by)
	}

	// A dashboard: the check comes before the apply, and has the same variables.
	const check = "check-dashboards.sh \"$env\" \"$plans/plan.json\" && "
	if strings.Contains(apply(nil), "check-dashboards.sh") {
		t.Error("there is a check of dashboards, and no dashboard")
	}
	for n, p := range map[string][]schema.PublishedApp{"alone": nil, "with settings": published} {
		by := deploySection(environmentsOf(defs), nil, nil, false, p, true)
		if !strings.Contains(by, check+"terraform apply ") || strings.Count(by, "-var-file=$settings") != map[string]int{"with settings": 2}[n] {
			t.Errorf("deploying a dashboard by hand, %s:\n%s", n, by)
		}
	}
}
