package generate

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// defsWithVariables is namedDefs, with variables for its function.
func defsWithVariables(variables map[string]any, envs ...parse.Definition) []parse.Definition {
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
	files := buildFiles(t, defsWithVariables(variables, envDef("dev", "dev"), envDef("live", "prod")), tableFor("dev", "live"))
	fn := parseJSON(t, files["rdk-managed/terraform/main.tf.json"])["module"].(map[string]any)["thumbnailer"].(map[string]any)
	want := map[string]any{"SAME": "50", "ALIKE": "7", "EMPTY": "",
		"PAGE_SIZE": `${var.settings["thumbnailer"]["variables.PAGE_SIZE"]}`, "LOG_BODIES": `${var.settings["thumbnailer"]["variables.LOG_BODIES"]}`}
	if diff := cmp.Diff(want, fn["variables"]); diff != "" {
		t.Error(diff)
	}
	if fn["environment"] != "${var.environment}" {
		t.Errorf("environment = %v", fn["environment"])
	}
	for env, want := range map[string]map[string]any{
		"dev":  {"variables.PAGE_SIZE": "50", "variables.LOG_BODIES": "true"},
		"live": {"variables.PAGE_SIZE": "200", "variables.LOG_BODIES": ""},
	} {
		got := parseJSON(t, files["rdk-managed/terraform/environments/"+env+".tfvars.json"])["settings"]
		if diff := cmp.Diff(map[string]any{"thumbnailer": want}, got); diff != "" {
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
		for p, text := range buildFiles(t, defsWithVariables(variables, envDef("dev", "dev"), envDef("live", "prod")), tableFor("dev", "live")) {
			if strings.HasSuffix(p, ".json") && strings.Contains(text, "settings") || strings.Contains(text, "## Variables that differ") {
				t.Errorf("%s: %s has settings, or a list of what differs", name, p)
			}
		}
	}
}

// A definition's attributes are used again after its module call.
func TestAModuleCallDoesNotChangeTheDefinition(t *testing.T) {
	variables := map[string]any{"PAGE_SIZE": schema.ByType{"default": 50, "prod": 200}, "SAME": 1}
	buildFiles(t, defsWithVariables(variables, envDef("dev", "dev"), envDef("live", "prod")), tableFor("dev", "live"))
	if diff := cmp.Diff(map[string]any{"PAGE_SIZE": schema.ByType{"default": 50, "prod": 200}, "SAME": 1}, variables); diff != "" {
		t.Error(diff)
	}
}

// No kind has a setting yet that a policy turns on or off. For one, off is written like
// any other value: plain if it is the same everywhere, and by reference if not.
func TestASettingThatIsOff(t *testing.T) {
	envs := []naming.Environment{{Name: "dev", Type: "dev"}, {Name: "live", Type: "prod"}}
	in := func(dev, live bool) map[string]settings.Value {
		from := settings.Source{File: "house.yaml", Key: "default"}
		return map[string]settings.Value{"dev": {Value: dev, Source: from}, "live": {Value: live, Source: from}}
	}
	for name, tt := range map[string]struct {
		in     map[string]settings.Value
		same   any
		call   any
		readme string
	}{
		"everywhere": {in(false, false), false, false, "false in every environment (a default, from `rdk/house.yaml`)"},
		"in one":     {in(false, true), nil, `${var.settings["f"]["safety.protected"]}`, "false in `dev`, true in `live` (a default, from `rdk/house.yaml`)"},
	} {
		t.Run(name, func(t *testing.T) {
			s := settings.Setting{Path: []string{"safety", "protected"}, Name: "safety.protected", In: tt.in, Same: tt.same}
			got := withSettings(parse.Definition{Name: "f"}, map[string]any{"memory_mb": 128}, []settings.Setting{s})
			want := map[string]any{"memory_mb": 128, "safety": map[string]any{"protected": tt.call}}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Error(diff)
			}
			if got := policyText(s, envs); got != tt.readme {
				t.Errorf("the README says %q, want %q", got, tt.readme)
			}
		})
	}
}

// A list of a definition's own is an input like any other: a reference if it differs. The README
// lists it, as no other part of it has a bucket's settings.
func TestAnOwnListByType(t *testing.T) {
	build := func(v any) map[string]string {
		defs := namedDefs(envDef("dev", "dev"), envDef("live", "prod"))
		for _, d := range defs {
			if d.Kind == "s3-bucket" {
				d.Attrs["cors_origins"] = v
			}
		}
		return buildFiles(t, defs, tableFor("dev", "live"))
	}
	bucket := func(files map[string]string) (string, any) {
		for name, m := range parseJSON(t, files["rdk-managed/terraform/main.tf.json"])["module"].(map[string]any) {
			if v, ok := m.(map[string]any)["cors_origins"]; ok {
				return name, v
			}
		}
		return "", nil
	}
	files := build(schema.ByType{"dev": []string{"https://a.example.com", "http://localhost:5173"}, "prod": []string{}})
	name, v := bucket(files)
	if want := `${var.settings["` + name + `"]["cors_origins"]}`; v != want {
		t.Errorf("the module gets %v, want %s", v, want)
	}
	for env, want := range map[string][]any{"dev": {"https://a.example.com", "http://localhost:5173"}, "live": {}} {
		got := parseJSON(t, files["rdk-managed/terraform/environments/"+env+".tfvars.json"])["settings"]
		if diff := cmp.Diff(map[string]any{name: map[string]any{"cors_origins": want}}, got); diff != "" {
			t.Errorf("%s: %s", env, diff)
		}
	}
	if want := "- `" + name + "`: `cors_origins` is `https://a.example.com, http://localhost:5173` in `dev`, empty in `live` (from `rdk/"; !strings.Contains(files["rdk-managed/README.md"], want) {
		t.Errorf("the README lacks %s", want)
	}
	for name, v := range map[string]any{"one list": []string{"https://a.example.com"}, "alike": schema.ByType{"default": []string{"https://a.example.com"}}} {
		files := build(v)
		if _, got := bucket(files); !cmp.Equal(got, []any{"https://a.example.com"}) {
			t.Errorf("%s: the module gets %v", name, got)
		}
		if strings.Contains(files["rdk-managed/README.md"], "## Variables that differ") || strings.Contains(files["rdk-managed/terraform/variables.tf.json"], `"settings"`) {
			t.Errorf("%s: it is among what differs", name)
		}
	}
}
