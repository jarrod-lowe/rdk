package settings

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/events"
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

func pool(clients map[string]any) parse.Definition {
	return parse.Definition{Kind: "user-pool", Name: "people", File: "people.yaml", Attrs: map[string]any{
		"name": "people", "description": "d", "scopes": map[string]any{"api": "d"}, "clients": clients}}
}

// A list in an entry of a map, by type of environment. What is the same everywhere is not in
// the variables files, whichever way it was written.
func TestListsByType(t *testing.T) {
	type byType = schema.ByType
	a, b := []string{"https://a.example.com/", "https://b.example.com/"}, []string{"https://b.example.com/", "https://a.example.com/"}
	d := pool(map[string]any{
		"cli": map[string]any{"description": "d", "return_to": a, "log_out_to": byType{"default": b, "prod": b}},
		"web": map[string]any{"description": "d", "return_to": byType{"default": a, "prod": b}, "log_out_to": byType{"dev": a, "prod": b}},
	})
	table, ds := Resolve([]parse.Definition{d, env("dev", "dev"), env("prod", "prod")})
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	same := map[string]any{}
	for _, v := range table.Variables("people") {
		same[v.Name] = v.Same
	}
	if diff := cmp.Diff(map[string]any{"clients.cli.return_to": a, "clients.cli.log_out_to": b, "clients.web.return_to": nil, "clients.web.log_out_to": nil}, same); diff != "" {
		t.Error(diff)
	}
	for e, want := range map[string][]string{"dev": a, "prod": b} {
		if diff := cmp.Diff(map[string]map[string]any{"people": {"clients.web.return_to": want, "clients.web.log_out_to": want}}, table.Varying(e)); diff != "" {
			t.Errorf("%s: %s", e, diff)
		}
	}
	// With no environments, it differs if two types do.
	if table, ds = Resolve([]parse.Definition{d}); len(ds) > 0 || !table.Varies() {
		t.Errorf("%+v", ds)
	}
}

// A list of a definition's own, such as the web pages that may use a bucket. An empty one is a
// value.
func TestAnOwnListByType(t *testing.T) {
	type byType = schema.ByType
	bucket := func(v any) parse.Definition {
		return parse.Definition{Kind: "s3-bucket", Name: "files", File: "files.yaml", Attrs: map[string]any{"name": "files", "cors_origins": v}}
	}
	a, b, none := []string{"https://a.example.com"}, []string{"https://b.example.com", "https://a.example.com"}, []string{}
	envs := []parse.Definition{env("test", "dev"), env("live", "prod")}
	for name, tt := range map[string]struct {
		value      any
		same       any
		test, live []string
	}{
		"one list":           {a, a, a, a},
		"one that is empty":  {none, none, none, none},
		"by type":            {byType{"default": a, "prod": b}, nil, a, b},
		"by type, and alike": {byType{"dev": a, "prod": a}, a, a, a},
		"none in prod":       {byType{"dev": a, "prod": none}, nil, a, none},
	} {
		table, ds := Resolve(append(slices.Clone(envs), bucket(tt.value)))
		variables := table.Variables("files")
		if len(ds) > 0 || len(variables) != 1 {
			t.Errorf("%s: %+v, %+v", name, variables, ds)
			continue
		}
		v := variables[0]
		if v.Name != "cors_origins" || v.OnlyForRdk() || v.IsText() || !reflect.DeepEqual(v.Same, tt.same) {
			t.Errorf("%s: %+v", name, v)
		}
		for e, want := range map[string][]string{"test": tt.test, "live": tt.live} {
			wantVarying := map[string]map[string]any{"files": {"cors_origins": want}}
			if tt.same != nil {
				wantVarying = map[string]map[string]any{}
			}
			if diff := cmp.Diff(wantVarying, table.Varying(e)); diff != "" {
				t.Errorf("%s: %s: %s", name, e, diff)
			}
		}
		if table.VariablesVary() != (tt.same == nil) {
			t.Errorf("%s: VariablesVary() = %v", name, table.VariablesVary())
		}
	}
	for name, tt := range map[string]struct {
		value       byType
		code, field string
	}{
		"no value for prod":     {byType{"dev": a}, diag.CodeEnvironmentValueMissing, "cors_origins"},
		"an environment's name": {byType{"default": a, "live": b}, diag.CodeEnvironmentTypeUnknown, "cors_origins.live"},
	} {
		defs := append(slices.Clone(envs), bucket(tt.value))
		if _, ds := Resolve(defs); len(ds) != 1 || ds[0].Code != tt.code || ds[0].Field != tt.field || ds[0].File != "files.yaml" {
			t.Errorf("%s: %+v", name, ds)
		}
		// A module gets it, so it is not among what has to be right before a file is fetched.
		if ds := CheckOnlyForRdk(defs); len(ds) > 0 {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}

// With no value at all it is refused before there are environments too.
func TestAnOwnListWithNoValues(t *testing.T) {
	d := parse.Definition{Kind: "s3-bucket", Name: "files", File: "files.yaml", Attrs: map[string]any{"name": "files", "cors_origins": schema.ByType{}}}
	if _, ds := Resolve([]parse.Definition{d}); len(ds) != 1 || ds[0].Code != diag.CodeEnvironmentValueMissing || ds[0].Field != "cors_origins" {
		t.Errorf("%+v", ds)
	}
}

// Only here are the environments known, and so whether a list that names no type reaches prod.
func TestAPageOfTheDevelopersOwnComputer(t *testing.T) {
	list := []string{"http://localhost:5173"}
	for name, tt := range map[string]struct {
		value any
		envs  []parse.Definition
		field string
	}{
		"one list":          {list, []parse.Definition{env("test", "dev"), env("live", "prod")}, "cors_origins[0]"},
		"the default":       {schema.ByType{"default": list}, []parse.Definition{env("live", "prod")}, "cors_origins.default[0]"},
		"no prod":           {list, []parse.Definition{env("test", "dev"), env("next", "stage")}, ""},
		"no environments":   {list, nil, ""},
		"prod has its own":  {schema.ByType{"default": list, "prod": []string{}}, []parse.Definition{env("live", "prod")}, ""},
		"only in test, dev": {schema.ByType{"dev": list, "prod": []string{}}, []parse.Definition{env("test", "dev"), env("live", "prod")}, ""},
	} {
		d := parse.Definition{Kind: "s3-bucket", Name: "files", File: "files.yaml", Attrs: map[string]any{"name": "files", "cors_origins": tt.value}}
		_, ds := Resolve(append(tt.envs, d))
		if tt.field == "" {
			if len(ds) > 0 {
				t.Errorf("%s: %+v", name, ds)
			}
			continue
		}
		if len(ds) != 1 || ds[0].Code != diag.CodeCORSOrigin || ds[0].Field != tt.field || ds[0].File != "files.yaml" || !strings.Contains(ds[0].Summary, "in live") {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}

func TestAListByTypeThatIsWrong(t *testing.T) {
	list := []string{"https://a.example.com/"}
	for name, tt := range map[string]struct {
		value       schema.ByType
		code, field string
	}{
		"no value for prod":     {schema.ByType{"dev": list}, diag.CodeEnvironmentValueMissing, "clients.web.return_to"},
		"empty":                 {schema.ByType{}, diag.CodeEnvironmentValueMissing, "clients.web.return_to"},
		"an environment's name": {schema.ByType{"default": list, "live": list}, diag.CodeEnvironmentTypeUnknown, "clients.web.return_to.live"},
	} {
		_, ds := Resolve([]parse.Definition{pool(map[string]any{"web": map[string]any{"description": "d", "return_to": tt.value, "log_out_to": list}}), env("live", "prod")})
		if len(ds) != 1 || ds[0].Code != tt.code || ds[0].Field != tt.field || ds[0].File != "people.yaml" {
			t.Errorf("%s: %+v", name, ds)
		}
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

// apiDocument is a small OpenAPI document, for a kind that reads one.
const apiDocument = `openapi: 3.1.0
info: { title: t, version: "1" }
x-rdk-function: fn
security: [{ aws: [] }]
paths: { /a: { get: { operationId: a, responses: { "204": { description: d } } } } }
components: { securitySchemes: { aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam } } }
`

// The module of a kind with variables by type must take them, as text, in an input with the
// field's name, and those of a list's objects as a map by their place. One with values by type in
// the objects of a map must take those as they are, in the same place, and so must one with a list of
// its own by type. Nothing else may be by
// type, as nothing else is looked at here.
func TestKindsWithItemsByType(t *testing.T) {
	if schema.DefaultType != policy.Default {
		t.Errorf("a definition's key is %q and a policy's %q", schema.DefaultType, policy.Default)
	}
	const reference = "${a reference}"
	// By the kind, the empty name that a map's item has, and the field.
	inAMap := map[string]bool{}
	for _, k := range kind.All() {
		for _, f := range k.Schema().Fields {
			if f.Type != schema.MapType || f.Item.Type != schema.ObjectType {
				continue
			}
			entry := map[string]any{}
			for _, i := range f.Item.Fields {
				if i.ByType {
					entry[i.Name] = reference
					inAMap[k.Name()+" "+f.Item.Name+" "+i.Name] = true
					if !strings.Contains(i.Description, "type of environment") {
						t.Errorf("%s: the description of %s does not say that it can be by type", k.Name(), i.Name)
					}
				}
			}
			if len(entry) == 0 {
				continue
			}
			inputs, err := k.(kind.Module).ModuleCall(map[string]any{"name": "x", "description": "x", f.Name: map[string]any{"KEY": entry}})
			if err != nil {
				t.Fatal(err)
			}
			got := inputs[f.Name].(map[string]any)["KEY"].(map[string]any)
			for name := range entry {
				if got[name] != reference {
					t.Errorf("%s: %s of %s is %v in the module's input", k.Name(), name, f.Name, got[name])
				}
			}
		}
	}
	if len(inAMap) == 0 {
		t.Error("no kind has values by type in a map, so this tested nothing of them")
	}
	// Who may have the events of a bus is for internal/sharedbus, and no module gets it as it is.
	const permissions = "event-bus " + events.PermissionsField
	var nested func(k string, f schema.Field)
	nested = func(k string, f schema.Field) {
		inner := f.Fields
		if f.Item != nil {
			inner = append(inner, *f.Item)
		}
		for _, i := range inner {
			if i.ByType && !inAMap[k+" "+f.Name+" "+i.Name] {
				t.Errorf("%s: %s has a field %s inside it that is by type", k, f.Name, i.Name)
			}
			nested(k, i)
		}
	}
	found, lists, ownLists, ownBools := 0, 0, 0, 0
	for _, k := range kind.All() {
		for _, f := range k.Schema().Fields {
			if f.Type == schema.ListType && f.Item.Type == schema.ObjectType && f.Item.Fields[0].ByType {
				lists++ // the rest are too, or none is: a test of parse checks
				entry := map[string]any{f.Item.Fields[0].Name: "${a reference}"}
				attrs := map[string]any{"name": "x", "description": "x"}
				if reader, ok := k.(kind.DocumentReader); ok {
					attrs, _ = reader.WithDocument(attrs, []byte("StartAt: A\nStates: { A: { Type: Succeed } }"))
				}
				attrs[f.Name] = map[string]any{"0": entry}
				inputs, err := k.(kind.Module).ModuleCall(attrs)
				if diff := cmp.Diff(map[string]any{"0": entry}, inputs[f.Name]); err != nil || diff != "" {
					t.Errorf("%s: %s: %v %s", k.Name(), f.Name, err, diff)
				}
				continue
			}
			if k.Name()+" "+f.Name != permissions {
				nested(k.Name(), f)
			}
			if !f.ByType {
				continue
			}
			if f.Type == schema.StringType || f.OnlyForRdk { // no module gets it: only rdk has a use for it
				if !strings.Contains(f.Description, "type of environment") {
					t.Errorf("%s: the description of %s does not say that it can be by type", k.Name(), f.Name)
				}
				continue
			}
			if f.Type == schema.ListType || f.Type == schema.BoolType { // it is one input, with the field's name
				if f.Type == schema.BoolType {
					ownBools++
				} else {
					ownLists++
				}
				attrs := map[string]any{"name": "x", "description": "x", f.Name: reference}
				if r, ok := k.(kind.DocumentReader); ok {
					var ds []diag.Diagnostic
					if attrs, ds = r.WithDocument(attrs, []byte(apiDocument)); len(ds) > 0 {
						t.Fatal(ds)
					}
				}
				inputs, err := k.(kind.Module).ModuleCall(attrs)
				if err != nil || inputs[f.Name] != reference {
					t.Errorf("%s: %s is %v in the module's input: %v", k.Name(), f.Name, inputs[f.Name], err)
				}
				if !strings.Contains(f.Description, "type of environment") {
					t.Errorf("%s: the description of %s does not say that it can be by type", k.Name(), f.Name)
				}
				continue
			}
			found++
			m, ok := k.(kind.Module)
			if !ok {
				t.Fatalf("%s has variables by type in %s and no module", k.Name(), f.Name)
			}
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
	if found == 0 || lists == 0 || ownLists == 0 || ownBools == 0 {
		t.Error("no kind has variables, a list, or true or false, by type, so this tested nothing")
	}
}

// Where a document is can be by type of environment, and only rdk has a use for it: rdk explain
// shows it, and no variable of Terraform is made of it.
func TestAnAddressThatOnlyRdkUses(t *testing.T) {
	api := func(openapi any) parse.Definition {
		return parse.Definition{Kind: "external-api", Name: "core", File: "core.yaml", Attrs: map[string]any{"name": "core", "openapi": openapi}}
	}
	envs := []parse.Definition{env("test", "dev"), env("live", "prod")}
	addresses := schema.ByType{"default": "https://a.example/", "prod": "https://b.example/"}
	defs := append(envs, api(addresses))
	table, ds := Resolve(defs)
	if v := table.Variables("core"); len(ds) > 0 || len(v) != 1 || v[0].Name != "openapi" || !v[0].OnlyForRdk() || v[0].For("prod").Value != "https://b.example/" {
		t.Errorf("%+v, %+v", v, ds)
	}
	if table.VariablesVary() || len(table.Varying("live")["core"]) > 0 {
		t.Error("it is a variable of Terraform's")
	}
	if ds := CheckOnlyForRdk(defs); len(ds) > 0 {
		t.Errorf("%+v", ds)
	}
	for code, given := range map[string]schema.ByType{
		diag.CodeEnvironmentValueMissing: {"dev": "https://a.example/"},
		diag.CodeEnvironmentTypeUnknown:  {"default": "https://a.example/", "test": "https://b.example/"},
	} {
		if ds := CheckOnlyForRdk(append(envs, api(given))); len(ds) != 1 || ds[0].Code != code || !strings.HasPrefix(ds[0].Field, "openapi") {
			t.Errorf("%s: %+v", code, ds)
		}
	}
}

// Whether a schedule runs is one value, or one for each type of environment. What a definition does not say is a
// setting with rdk's own default, for rdk explain, and what it says is a variable: never both.
func TestTrueOrFalseByType(t *testing.T) {
	schedule := func(enabled any) parse.Definition {
		attrs := map[string]any{"name": "sweep", "every": "2 hours"}
		if enabled != nil {
			attrs["enabled"] = enabled
		}
		return parse.Definition{Kind: "schedule", Name: "sweep", File: "sweep.yaml", Attrs: attrs}
	}
	envs := []parse.Definition{env("test", "dev"), env("live", "prod")}
	isSetting := func(table Table) bool {
		return slices.ContainsFunc(table.All("sweep"), func(s Setting) bool { return s.Name == "enabled" })
	}
	table, ds := Resolve(append(envs, schedule(schema.ByType{"default": true, "dev": false})))
	v := table.Variables("sweep")
	if len(ds) > 0 || len(v) != 1 || v[0].Name != "enabled" || v[0].OnlyForRdk() || v[0].Same != nil || v[0].For("prod").Value != "true" || v[0].For("dev").Value != "false" || !v[0].InReadmeList() {
		t.Errorf("%+v, %+v", v, ds)
	}
	if isSetting(table) || !table.VariablesVary() || len(table.Varying("live")["sweep"]) != 1 {
		t.Errorf("%+v", table.All("sweep"))
	}
	table, _ = Resolve(append(envs, schedule(false)))
	if v := table.Variables("sweep"); len(v) != 1 || v[0].Same != "false" || isSetting(table) {
		t.Errorf("%+v", v)
	}
	table, _ = Resolve(append(envs, schedule(nil)))
	if v := table.Variables("sweep"); len(v) != 0 || !isSetting(table) {
		t.Errorf("%+v", v)
	}
	if _, ds := Resolve(append(envs, schedule(schema.ByType{"dev": false}))); len(ds) != 1 || ds[0].Code != diag.CodeEnvironmentValueMissing {
		t.Errorf("%+v", ds)
	}
}
