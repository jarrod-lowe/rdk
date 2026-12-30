package generate

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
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
	with := checksSection(environmentsOf(defs), []codecheck.Name{codecheck.GoTest})
	if !strings.Contains(with, "- `go-test`: ") {
		t.Errorf("the section does not name go-test:\n%s", with)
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
