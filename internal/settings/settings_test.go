package settings

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func env(name, typ string) parse.Definition {
	return parse.Definition{Kind: "environment", Name: name, File: name + ".yaml", Attrs: map[string]any{"name": name, "type": typ}}
}

func function(name string, attrs map[string]any) parse.Definition {
	return parse.Definition{Kind: "lambda", Name: name, File: name + ".yaml", Attrs: attrs}
}

type values = map[string]any

// sizes is a policy with sizes for lambda, each with its memory_mb.
func sizes(file string, bySize map[string]values) parse.Definition {
	byName := map[string]any{}
	for name, v := range bySize {
		byName[name] = map[string]any{"memory_mb": v}
	}
	return parse.Definition{Kind: "policy", Name: strings.TrimSuffix(file, ".yaml"), File: file,
		Attrs: map[string]any{"sizes": map[string]any{"lambda": byName}}}
}

// defaults is a policy with defaults for lambda.
func defaults(file string, bySetting map[string]values) parse.Definition {
	m := map[string]any{}
	for name, v := range bySetting {
		m[name] = v
	}
	return parse.Definition{Kind: "policy", Name: strings.TrimSuffix(file, ".yaml"), File: file,
		Attrs: map[string]any{"defaults": map[string]any{"lambda": m}}}
}

// The first that says something: the definition or its size, a policy's default for the
// type, its `default`, and rdk's own.
func TestDefaults(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("stage", "stage"), env("prod-eu", "prod")}
	logs := func(v values) map[string]values { return map[string]values{"log_retention_days": v} }
	type in = map[string]Value
	for name, tt := range map[string]struct {
		envs     []parse.Definition
		attrs    map[string]any
		policies []parse.Definition
		want     map[string]in // by setting
		same     any           // of the first
	}{
		"by type, and default for the rest": {envs, nil, []parse.Definition{defaults("house.yaml", logs(values{"default": 7, "prod": 365}))},
			map[string]in{"log_retention_days": {"dev": {7, Source{File: "house.yaml", Key: "default"}}, "stage": {7, Source{File: "house.yaml", Key: "default"}}, "prod-eu": {365, Source{File: "house.yaml", Key: "prod"}}}}, nil},
		"rdk's own for a type that is not listed": {envs, nil, []parse.Definition{defaults("house.yaml", logs(values{"prod": 365}))},
			map[string]in{"log_retention_days": {"dev": {30, Source{}}, "stage": {30, Source{}}, "prod-eu": {365, Source{File: "house.yaml", Key: "prod"}}}}, nil},
		"from two policies": {envs, nil, []parse.Definition{defaults("a.yaml", logs(values{"default": 7})), defaults("b.yaml", logs(values{"prod": 365}))},
			map[string]in{"log_retention_days": {"dev": {7, Source{File: "a.yaml", Key: "default"}}, "stage": {7, Source{File: "a.yaml", Key: "default"}}, "prod-eu": {365, Source{File: "b.yaml", Key: "prod"}}}}, nil},
		"the definition's own value is first": {envs, map[string]any{"log_retention_days": 14}, []parse.Definition{defaults("house.yaml", logs(values{"default": 7}))}, map[string]in{}, nil},
		"a size is first": {envs, map[string]any{"size": "large"}, []parse.Definition{defaults("house.yaml", map[string]values{"memory_mb": {"default": 256}}), sizes("sizes.yaml", map[string]values{"large": {"default": 384}})},
			map[string]in{"memory_mb": {"dev": {384, Source{"sizes.yaml", "large", "default"}}, "stage": {384, Source{"sizes.yaml", "large", "default"}}, "prod-eu": {384, Source{"sizes.yaml", "large", "default"}}}}, 384},
		"only for a type that no environment has": {envs[:1], nil, []parse.Definition{defaults("house.yaml", logs(values{"prod": 365}))}, map[string]in{}, nil},
		"no environment, one value":               {nil, nil, []parse.Definition{defaults("house.yaml", logs(values{"default": 7}))}, map[string]in{"log_retention_days": {}}, 7},
		"no environment, and rdk's own for some":  {nil, nil, []parse.Definition{defaults("house.yaml", logs(values{"prod": 365}))}, map[string]in{"log_retention_days": {}}, nil},
		"no environment, and a value for each":    {nil, nil, []parse.Definition{defaults("house.yaml", logs(values{"dev": 7, "stage": 7, "prod": 7}))}, map[string]in{"log_retention_days": {}}, 7},
	} {
		t.Run(name, func(t *testing.T) {
			table, ds := Resolve(append(append(slices.Clone(tt.envs), tt.policies...), function("f", tt.attrs)))
			if len(ds) > 0 {
				t.Fatalf("%+v", ds)
			}
			got := map[string]in{}
			for _, s := range table.Of("f") {
				got[s.Name] = s.In
				k, _ := kind.Lookup("lambda")
				f, _ := k.Schema().Field(s.Name)
				for _, e := range tt.envs { // rdk explain must say the same
					if why := table.Why(function("f", tt.attrs), f, e.Attrs["type"].(string)); why[0] != s.In[e.Name] || why[len(why)-1] != (Value{Value: f.RdkDefault}) {
						t.Errorf("%s in %s: %+v, want %+v first and rdk's own last", s.Name, e.Name, why, s.In[e.Name])
					}
				}
				if s.Same != tt.same {
					t.Errorf("%s: same everywhere: %v, want %v", s.Name, s.Same, tt.same)
				}
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Error(diff)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	large := function("f", map[string]any{"size": "large"})
	for name, tt := range map[string]struct {
		values values
		envs   []parse.Definition
		in     map[string]any // by environment
		same   any
	}{
		"default for the types that are not listed": {values{"default": 384, "prod": 512},
			[]parse.Definition{env("dev", "dev"), env("stage", "stage"), env("prod", "prod")}, map[string]any{"dev": 384, "stage": 384, "prod": 512}, nil},
		"by type, not by name": {values{"dev": 128, "prod": 512},
			[]parse.Definition{env("test", "dev"), env("prod-eu", "prod"), env("prod-us", "prod")}, map[string]any{"test": 128, "prod-eu": 512, "prod-us": 512}, nil},
		"one value":                                {values{"default": 256}, []parse.Definition{env("dev", "dev"), env("prod", "prod")}, map[string]any{"dev": 256, "prod": 256}, 256},
		"one value, written twice":                 {values{"dev": 256, "prod": 256}, []parse.Definition{env("dev", "dev"), env("prod", "prod")}, map[string]any{"dev": 256, "prod": 256}, 256},
		"the other value is for no environment":    {values{"default": 384, "prod": 512}, []parse.Definition{env("dev", "dev")}, map[string]any{"dev": 384}, 384},
		"no environment, one value":                {values{"default": 256}, nil, map[string]any{}, 256},
		"no environment, and values that differ":   {values{"default": 384, "prod": 512}, nil, map[string]any{}, nil},
		"a type that no environment has is absent": {values{"dev": 128}, []parse.Definition{env("dev", "dev")}, map[string]any{"dev": 128}, 128},
	} {
		t.Run(name, func(t *testing.T) {
			table, ds := Resolve(append([]parse.Definition{large, sizes("sizes.yaml", map[string]values{"large": tt.values})}, tt.envs...))
			if len(ds) > 0 {
				t.Fatalf("%+v", ds)
			}
			got := table.Of("f")
			if len(got) != 1 || got[0].Name != "memory_mb" {
				t.Fatalf("%+v", got)
			}
			in := map[string]any{}
			for e, v := range got[0].In {
				in[e] = v.Value
			}
			if diff := cmp.Diff(tt.in, in); diff != "" || got[0].Same != tt.same {
				t.Errorf("same everywhere: %v, want %v; (-want +got):\n%s", got[0].Same, tt.same, diff)
			}
			if table.Varies() != (tt.same == nil) {
				t.Errorf("Varies() = %v", table.Varies())
			}
		})
	}
}

func TestAValueKeepsWhereItCameFrom(t *testing.T) {
	table, _ := Resolve([]parse.Definition{env("dev", "dev"), env("prod", "prod"),
		function("f", map[string]any{"size": "large"}), function("g", map[string]any{"memory_mb": 1024}), function("h", map[string]any{}),
		sizes("sizes.yaml", map[string]values{"large": {"default": 384, "prod": 512}})})
	in := table.Of("f")[0].In
	if got, want := in["dev"].Source, (Source{"sizes.yaml", "large", "default"}); got != want {
		t.Errorf("dev: %+v", got)
	}
	if got, want := in["prod"].Source, (Source{"sizes.yaml", "large", "prod"}); got != want {
		t.Errorf("prod: %+v", got)
	}
	if len(table.Of("g"))+len(table.Of("h")) != 0 {
		t.Error("a function with no size got something from a policy")
	}
	if diff := cmp.Diff(map[string]map[string]any{"f": {"memory_mb": 512}}, table.Varying("prod")); diff != "" {
		t.Error(diff)
	}
}

// The text is what the design promises.
func TestMessages(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod-eu", "prod")}
	large := function("thumbnailer", map[string]any{"size": "large"})
	both := map[string]values{"small": {"default": 128}, "large": {"default": 384, "prod": 512}}
	for name, tt := range map[string]struct {
		defs                   []parse.Definition
		code, file, text, hint string
	}{
		"a size that is not defined": {[]parse.Definition{function("thumbnailer", map[string]any{"size": "lareg"}), sizes("sizes.yaml", both)},
			diag.CodeSizeUnknown, "thumbnailer.yaml", `"size" is "lareg", which no policy defines for lambda`, "the sizes for lambda are large and small"},
		"no size at all": {[]parse.Definition{large},
			diag.CodeSizeUnknown, "thumbnailer.yaml", `"size" is "large", and no policy defines any size for lambda`,
			"add a file such as rdk/sizes.yaml:\n  kind: policy\n  name: sizes\n  description: What each size means\n  sizes:\n    lambda:\n      large: { memory_mb: { default: 384, prod: 512 } }"},
		"size and memory_mb": {[]parse.Definition{function("thumbnailer", map[string]any{"size": "large", "memory_mb": 256}), sizes("sizes.yaml", both)},
			diag.CodeSizeWithSetting, "thumbnailer.yaml", `both "size" and "memory_mb" are given`, `keep "size", or keep "memory_mb", which is then the same in every environment`},
		"a type with no value, in a size that nothing uses": {[]parse.Definition{sizes("sizes.yaml", map[string]values{"large": {"prod": 512}})},
			diag.CodeSizeIncomplete, "sizes.yaml", `"sizes.lambda.large.memory_mb" has no value for the type dev, which the environment dev has`,
			"add dev, or add default for every type that is not listed"},
		"the name of an environment": {[]parse.Definition{sizes("sizes.yaml", map[string]values{"large": {"default": 384, "prod-eu": 512}})},
			diag.CodePolicyTypeUnknown, "sizes.yaml", `"sizes.lambda.large.memory_mb" has the key "prod-eu", which is not a type of environment`,
			"the keys are dev, stage, prod and default. The environment prod-eu has the type prod"},
		"the name of an environment, in a default": {[]parse.Definition{defaults("house.yaml", map[string]values{"log_retention_days": {"prod-eu": 365}})},
			diag.CodePolicyTypeUnknown, "house.yaml", `"defaults.lambda.log_retention_days" has the key "prod-eu", which is not a type of environment`,
			"the keys are dev, stage, prod and default. The environment prod-eu has the type prod"},
		"one default, twice": {[]parse.Definition{defaults("house.yaml", map[string]values{"log_retention_days": {"default": 7, "prod": 365}}), defaults("more.yaml", map[string]values{"log_retention_days": {"prod": 731}})},
			diag.CodeDefaultDuplicate, "more.yaml", `"defaults.lambda.log_retention_days.prod" is also given in house.yaml`, "keep one of the two"},
		"twice": {[]parse.Definition{sizes("sizes.yaml", map[string]values{"large": {"default": 384}}), sizes("more.yaml", map[string]values{"large": {"default": 512}})},
			diag.CodeSizeDuplicate, "sizes.yaml", `the size "large" for lambda is also defined in more.yaml`, "keep one of the two"},
	} {
		t.Run(name, func(t *testing.T) {
			defs := append(slices.Clone(envs), tt.defs...)
			for range 2 { // in any order
				_, ds := Resolve(defs)
				if len(ds) != 1 {
					t.Fatalf("%d diagnostics: %+v", len(ds), ds)
				}
				if d := ds[0]; d.Code != tt.code || d.File != tt.file || d.Summary != tt.text || d.Hint != tt.hint {
					t.Errorf("%+v", d)
				}
				slices.Reverse(defs)
			}
		})
	}
}

func TestASizeWithNoValueIsRefusedWithoutEnvironments(t *testing.T) {
	_, ds := Resolve([]parse.Definition{sizes("sizes.yaml", map[string]values{"large": {}})})
	if len(ds) != 1 || ds[0].Code != diag.CodeSizeIncomplete {
		t.Errorf("%+v", ds)
	}
}

// A kind whose settings a size gives must let a definition ask for one, and a kind
// that has no such setting must not. The module must take what a size gives.
func TestKindsWithSizes(t *testing.T) {
	for _, k := range kind.All() {
		size, asks := k.Schema().Field(SizeField)
		sized := sizedSettings(k.Name())
		if asks != (len(sized) > 0) {
			t.Errorf("%s: it has the field size: %v; the settings that a size gives: %v", k.Name(), asks, sized)
		}
		if !asks {
			continue
		}
		if size.Type != schema.IdentifierType || size.Required {
			t.Errorf("%s: the field size is %+v", k.Name(), size)
		}
		m, ok := k.(kind.Module)
		if !ok {
			t.Fatalf("%s has sizes and no module", k.Name())
		}
		inputs, err := m.ModuleCall(map[string]any{"name": "x", "description": "x"})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range sized {
			if _, ok := inputs[s]; !ok {
				t.Errorf("%s: its module has no input %q", k.Name(), s)
			}
			if f, _ := k.Schema().Field(s); f.RdkDefault == nil {
				t.Errorf("%s: %s has no RdkDefault, which the README names", k.Name(), s)
			}
		}
	}
}

// What a policy gives goes to the module as it is, so the module's input must have the
// setting's name, and take the value of a definition as it is. RdkDefault must be what
// the module gets with nothing said, unless it is left to the module.
func TestKindsWithDefaults(t *testing.T) {
	for _, k := range kind.All() {
		for _, f := range k.Schema().Fields {
			if f.RdkDefault == nil {
				continue
			}
			m, ok := k.(kind.Module)
			if !ok {
				t.Fatalf("%s has a default for %s and no module", k.Name(), f.Name)
			}
			given, err := m.ModuleCall(map[string]any{"name": "x", "description": "x", f.Name: 12345})
			if err != nil {
				t.Fatal(err)
			}
			if given[f.Name] != 12345 {
				t.Errorf("%s: %s: the module gets %v, want the definition's 12345", k.Name(), f.Name, given[f.Name])
			}
			left, err := m.ModuleCall(map[string]any{"name": "x", "description": "x"})
			if err != nil {
				t.Fatal(err)
			}
			if v, ok := left[f.Name]; ok && v != f.RdkDefault {
				t.Errorf("%s: %s: rdk's own default is %v and the module gets %v", k.Name(), f.Name, f.RdkDefault, v)
			}
		}
	}
}
