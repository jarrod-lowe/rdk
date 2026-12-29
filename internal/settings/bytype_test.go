package settings

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func withVariable(value any) parse.Definition {
	return function("list-notes", map[string]any{"variables": map[string]any{"PAGE_SIZE": value}})
}

func TestVariables(t *testing.T) {
	type byType = schema.ByType
	envs := []parse.Definition{env("test", "dev"), env("prod-eu", "prod"), env("prod-us", "prod")}
	for name, tt := range map[string]struct {
		value any
		envs  []parse.Definition
		in    map[string]any // by environment
		same  any
	}{
		"one value":                              {50, envs, map[string]any{"test": "50", "prod-eu": "50", "prod-us": "50"}, "50"},
		"default for the types not listed":       {byType{"default": 50, "prod": 200}, envs, map[string]any{"test": "50", "prod-eu": "200", "prod-us": "200"}, nil},
		"a type with no environment, and no own": {byType{"dev": 50, "prod": 200}, envs, map[string]any{"test": "50", "prod-eu": "200", "prod-us": "200"}, nil},
		"the same text, of two types":            {byType{"dev": 50, "prod": "50"}, envs, map[string]any{"test": "50", "prod-eu": "50", "prod-us": "50"}, "50"},
		"true and its text":                      {byType{"dev": true, "prod": "true"}, envs, map[string]any{"test": "true", "prod-eu": "true", "prod-us": "true"}, "true"},
		"empty in all":                           {byType{"default": ""}, envs, map[string]any{"test": "", "prod-eu": "", "prod-us": ""}, ""},
		"empty in one":                           {byType{"default": "", "prod": "x"}, envs, map[string]any{"test": "", "prod-eu": "x", "prod-us": "x"}, nil},
		"the other value is for no environment":  {byType{"default": 50, "stage": 7}, envs, map[string]any{"test": "50", "prod-eu": "50", "prod-us": "50"}, "50"},
		"no environments, one value":             {byType{"prod": 200}, nil, map[string]any{}, "200"},
		"no environments, and values that vary":  {byType{"default": 50, "prod": 200}, nil, map[string]any{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			table, ds := Resolve(append([]parse.Definition{withVariable(tt.value)}, tt.envs...))
			if len(ds) > 0 {
				t.Fatalf("%+v", ds)
			}
			variables := table.Variables("list-notes")
			if len(variables) != 1 || variables[0].Name != "variables.PAGE_SIZE" || !slices.Equal(variables[0].Path, []string{"variables", "PAGE_SIZE"}) {
				t.Fatalf("%+v", variables)
			}
			in := map[string]any{}
			for e, v := range variables[0].In {
				in[e] = v.Value
				if v.Source != (Source{File: "list-notes.yaml"}) {
					t.Errorf("the source in %s is %+v", e, v.Source)
				}
			}
			if diff := cmp.Diff(tt.in, in); diff != "" {
				t.Error(diff)
			}
			if variables[0].Same != tt.same {
				t.Errorf("same everywhere: %#v, want %#v", variables[0].Same, tt.same)
			}
			// Only what differs is in the variables files.
			if got := table.Varies(); got != (tt.same == nil) || got != table.VariablesVary() {
				t.Errorf("Varies() = %v, VariablesVary() = %v", got, table.VariablesVary())
			}
			for e, want := range tt.in {
				values := map[string]map[string]any{}
				if tt.same == nil {
					values["list-notes"] = map[string]any{"variables.PAGE_SIZE": want}
				}
				if diff := cmp.Diff(values, table.Varying(e)); diff != "" {
					t.Errorf("in %s: %s", e, diff)
				}
			}
		})
	}
}

// What a policy gives and what a definition gives are side by side in one variables file.
func TestVariablesAreBesideWhatPoliciesGive(t *testing.T) {
	d := function("f", map[string]any{"size_policy": "large", "variables": map[string]any{"A_A": schema.ByType{"dev": 1, "prod": 2}, "B_B": schema.ByType{"dev": 3, "prod": 4}}})
	table, ds := Resolve([]parse.Definition{d, sizes("sizes.yaml", map[string]values{"large": {"default": 384, "prod": 512}}), env("dev", "dev"), env("prod", "prod")})
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	want := map[string]map[string]any{"f": {"memory_mb": 512, "variables.A_A": "2", "variables.B_B": "4"}}
	if diff := cmp.Diff(want, table.Varying("prod")); diff != "" {
		t.Error(diff)
	}
}

func TestVariablesThatAreWrong(t *testing.T) {
	type byType = schema.ByType
	const field = "variables.PAGE_SIZE"
	for name, tt := range map[string]struct {
		value                      byType
		envs                       []parse.Definition
		code, field, summary, hint string
	}{
		"no value for a type": {byType{"prod": 200}, []parse.Definition{env("test", "dev"), env("prod", "prod")},
			diag.CodeEnvironmentValueMissing, field, `"variables.PAGE_SIZE" has no value for the type dev, which the environment test has`, "add dev, or add default for every type that is not listed"},
		"no value for a type that two have": {byType{"prod": 200}, []parse.Definition{env("test", "dev"), env("dev", "dev")},
			diag.CodeEnvironmentValueMissing, field, `"variables.PAGE_SIZE" has no value for the type dev, which the environments dev and test have`, "add dev, or add default for every type that is not listed"},
		"empty": {byType{}, []parse.Definition{env("test", "dev")},
			diag.CodeEnvironmentValueMissing, field, `"variables.PAGE_SIZE" has no value for the type dev, which the environment test has`, "add dev, or add default for every type that is not listed"},
		"empty, with no environments": {byType{}, nil,
			diag.CodeEnvironmentValueMissing, field, `"variables.PAGE_SIZE" has no value`, "add default, or the types of environment: dev, stage, prod"},
		"an environment's name": {byType{"default": 50, "prod-eu": 200}, []parse.Definition{env("prod-eu", "prod")},
			diag.CodeEnvironmentTypeUnknown, field + ".prod-eu", `"variables.PAGE_SIZE" has the key "prod-eu", which is not a type of environment`, "the keys are dev, stage, prod and default. The environment prod-eu has the type prod"},
		"another key": {byType{"default": 50, "production": 200}, []parse.Definition{env("prod-eu", "prod")},
			diag.CodeEnvironmentTypeUnknown, field + ".production", `"variables.PAGE_SIZE" has the key "production", which is not a type of environment`, "the keys are dev, stage, prod and default"},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := Resolve(append([]parse.Definition{withVariable(tt.value)}, tt.envs...))
			want := []diag.Diagnostic{{Code: tt.code, File: "list-notes.yaml", Field: tt.field, Summary: tt.summary, Hint: tt.hint}}
			if diff := cmp.Diff(want, ds); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// The module of a kind with variables by type must take them, as text, in an input with the
// field's name, and those of a list's objects as a map by their place. Only a kind's own field may
// be one of the two, as nothing else is looked at here.
func TestKindsWithItemsByType(t *testing.T) {
	if schema.DefaultType != policy.Default {
		t.Errorf("a definition's key is %q and a policy's %q", schema.DefaultType, policy.Default)
	}
	var nested func(k string, f schema.Field)
	nested = func(k string, f schema.Field) {
		inner := f.Fields
		if f.Item != nil {
			inner = append(inner, *f.Item)
		}
		for _, i := range inner {
			if i.ByType {
				t.Errorf("%s: %s has a field %s inside it that is by type", k, f.Name, i.Name)
			}
			nested(k, i)
		}
	}
	found, lists := 0, 0
	for _, k := range kind.All() {
		for _, f := range k.Schema().Fields {
			if f.Type == schema.ListType && f.Item.Type == schema.ObjectType && f.Item.Fields[0].ByType {
				lists++ // the rest are too, or none is: a test of parse checks
				entry := map[string]any{f.Item.Fields[0].Name: "${a reference}"}
				inputs, err := k.(kind.Module).ModuleCall(map[string]any{"name": "x", "description": "x", f.Name: map[string]any{"0": entry}})
				if diff := cmp.Diff(map[string]any{"0": entry}, inputs[f.Name]); err != nil || diff != "" {
					t.Errorf("%s: %s: %v %s", k.Name(), f.Name, err, diff)
				}
				continue
			}
			nested(k.Name(), f)
			if !f.ByType {
				continue
			}
			found++
			m, ok := k.(kind.Module)
			if !ok {
				t.Fatalf("%s has variables by type in %s and no module", k.Name(), f.Name)
			}
			const reference = "${a reference}"
			inputs, err := m.ModuleCall(map[string]any{"name": "x", "description": "x", f.Name: map[string]any{"KEY": reference}})
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(map[string]string{"KEY": reference}, inputs[f.Name]); diff != "" {
				t.Errorf("%s: %s: %s", k.Name(), f.Name, diff)
			}
			if !strings.Contains(f.Description, "type of environment") {
				t.Errorf("%s: the description of %s does not say that a value can be by type", k.Name(), f.Name)
			}
		}
	}
	if found == 0 || lists == 0 {
		t.Error("no kind has variables, or a list, by type, so this tested nothing")
	}
}
