package generate

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// withVariables is namedDefs, with variables for its function.
func withVariables(variables map[string]any, envs ...parse.Definition) []parse.Definition {
	defs := namedDefs(envs...)
	for _, d := range defs {
		if d.Kind == "lambda" {
			d.Attrs["variables"] = variables
		}
	}
	return defs
}

// Only what differs between environments is in the variables files. The function gets
// text, so everything is text in both places.
func TestVariablesByType(t *testing.T) {
	variables := map[string]any{
		"SAME": 50, "ALIKE": schema.ByType{"default": 7, "prod": "7"}, "EMPTY": "",
		"PAGE_SIZE": schema.ByType{"default": 50, "prod": 200}, "LOG_BODIES": schema.ByType{"dev": true, "prod": ""},
	}
	files := buildFiles(t, withVariables(variables, envDef("dev", "dev"), envDef("live", "prod")), tableFor("dev", "live"))
	fn := parseJSON(t, files["rdk-managed/terraform/main.tf.json"])["module"].(map[string]any)["thumbnailer"].(map[string]any)
	want := map[string]any{"SAME": "50", "ALIKE": "7", "EMPTY": "",
		"PAGE_SIZE": `${var.settings["thumbnailer"]["variables"]["PAGE_SIZE"]}`, "LOG_BODIES": `${var.settings["thumbnailer"]["variables"]["LOG_BODIES"]}`}
	if diff := cmp.Diff(want, fn["variables"]); diff != "" {
		t.Error(diff)
	}
	if fn["environment"] != "${var.environment}" {
		t.Errorf("environment = %v", fn["environment"])
	}
	for env, want := range map[string]map[string]any{"dev": {"PAGE_SIZE": "50", "LOG_BODIES": "true"}, "live": {"PAGE_SIZE": "200", "LOG_BODIES": ""}} {
		got := parseJSON(t, files["rdk-managed/terraform/environments/"+env+".tfvars.json"])["settings"]
		if diff := cmp.Diff(map[string]any{"thumbnailer": map[string]any{"variables": want}}, got); diff != "" {
			t.Errorf("%s: %s", env, diff)
		}
	}
	settings := parseJSON(t, files["rdk-managed/terraform/variables.tf.json"])["variable"].(map[string]any)["settings"].(map[string]any)
	if settings["type"] != "any" || !strings.Contains(settings["description"].(string), "definitions") {
		t.Errorf("the variable settings is %v", settings)
	}
	const section = `
## Variables that differ between environments

A definition gives each of these a value for each type of environment. Any other variable
in a definition is the same everywhere.

- ` + "`thumbnailer`: `LOG_BODIES` is `true` in `dev`, empty in `live` (from `rdk/thumbnailer.yaml`)" + `
- ` + "`thumbnailer`: `PAGE_SIZE` is `50` in `dev`, `200` in `live` (from `rdk/thumbnailer.yaml`)" + `

## `
	if !strings.Contains(files["rdk-managed/README.md"], section) {
		t.Errorf("the README lacks%s", section)
	}
}

func TestVariablesThatDoNotDiffer(t *testing.T) {
	for name, variables := range map[string]map[string]any{
		"none": nil, "one value": {"PAGE_SIZE": 50}, "by type, the same": {"PAGE_SIZE": schema.ByType{"dev": 50, "default": "50"}},
	} {
		for p, text := range buildFiles(t, withVariables(variables, envDef("dev", "dev"), envDef("live", "prod")), tableFor("dev", "live")) {
			if strings.HasSuffix(p, ".json") && strings.Contains(text, "settings") || strings.Contains(text, "## Variables that differ") {
				t.Errorf("%s: %s has settings, or a list of what differs", name, p)
			}
		}
	}
}

// A definition's attributes are used again after its module call.
func TestAModuleCallDoesNotChangeTheDefinition(t *testing.T) {
	variables := map[string]any{"PAGE_SIZE": schema.ByType{"default": 50, "prod": 200}, "SAME": 1}
	buildFiles(t, withVariables(variables, envDef("dev", "dev"), envDef("live", "prod")), tableFor("dev", "live"))
	if diff := cmp.Diff(map[string]any{"PAGE_SIZE": schema.ByType{"default": 50, "prod": 200}, "SAME": 1}, variables); diff != "" {
		t.Error(diff)
	}
}
