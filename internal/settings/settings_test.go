package settings

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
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
	return parse.Definition{Kind: "policy/lambda", Name: strings.TrimSuffix(file, ".yaml"), File: file,
		Attrs: map[string]any{"sizes": byName}}
}

// defaults is a policy with defaults for lambda.
func defaults(file string, bySetting map[string]values) parse.Definition {
	m := map[string]any{}
	for name, v := range bySetting {
		m[name] = v
	}
	return parse.Definition{Kind: "policy/lambda", Name: strings.TrimSuffix(file, ".yaml"), File: file,
		Attrs: map[string]any{"defaults": m}}
}

// The first that says something: the definition or its size, a policy's default for the
// type, its `default`, and rdk's own.
func TestDefaults(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("stage", "stage"), env("prod-eu", "prod")}
	logs := func(v values) map[string]values { return map[string]values{"timeout_seconds": v} }
	type in = map[string]Value
	for name, tt := range map[string]struct {
		envs     []parse.Definition
		attrs    map[string]any
		policies []parse.Definition
		want     map[string]in // by setting
		same     any           // of the first
	}{
		"by type, and default for the rest": {envs, nil, []parse.Definition{defaults("house.yaml", logs(values{"default": 7, "prod": 365}))},
			map[string]in{"timeout_seconds": {"dev": {7, Source{File: "house.yaml", Key: "default"}}, "stage": {7, Source{File: "house.yaml", Key: "default"}}, "prod-eu": {365, Source{File: "house.yaml", Key: "prod"}}}}, nil},
		"rdk's own for a type that is not listed": {envs, nil, []parse.Definition{defaults("house.yaml", logs(values{"prod": 365}))},
			map[string]in{"timeout_seconds": {"dev": {10, Source{}}, "stage": {10, Source{}}, "prod-eu": {365, Source{File: "house.yaml", Key: "prod"}}}}, nil},
		"from two policies": {envs, nil, []parse.Definition{defaults("a.yaml", logs(values{"default": 7})), defaults("b.yaml", logs(values{"prod": 365}))},
			map[string]in{"timeout_seconds": {"dev": {7, Source{File: "a.yaml", Key: "default"}}, "stage": {7, Source{File: "a.yaml", Key: "default"}}, "prod-eu": {365, Source{File: "b.yaml", Key: "prod"}}}}, nil},
		"the definition's own value is first": {envs, map[string]any{"timeout_seconds": 14}, []parse.Definition{defaults("house.yaml", logs(values{"default": 7}))}, map[string]in{}, nil},
		"a size is first": {envs, map[string]any{"size_policy": "large"}, []parse.Definition{defaults("house.yaml", map[string]values{"memory_mb": {"default": 256}}), sizes("sizes.yaml", map[string]values{"large": {"default": 384}})},
			map[string]in{"memory_mb": {"dev": {384, Source{File: "sizes.yaml", Key: "default", Field: "size", Entry: "large"}}, "stage": {384, Source{File: "sizes.yaml", Key: "default", Field: "size", Entry: "large"}}, "prod-eu": {384, Source{File: "sizes.yaml", Key: "default", Field: "size", Entry: "large"}}}}, 384},
		"only for a type that no environment has": {envs[:1], nil, []parse.Definition{defaults("house.yaml", logs(values{"prod": 365}))}, map[string]in{}, nil},
		"no environment, one value":               {nil, nil, []parse.Definition{defaults("house.yaml", logs(values{"default": 7}))}, map[string]in{"timeout_seconds": {}}, 7},
		"no environment, and rdk's own for some":  {nil, nil, []parse.Definition{defaults("house.yaml", logs(values{"prod": 365}))}, map[string]in{"timeout_seconds": {}}, nil},
		"no environment, and a value for each":    {nil, nil, []parse.Definition{defaults("house.yaml", logs(values{"dev": 7, "stage": 7, "prod": 7}))}, map[string]in{"timeout_seconds": {}}, 7},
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
					if why := table.Why(function("f", tt.attrs), s, e.Attrs["type"].(string)); why[0] != s.In[e.Name] || why[len(why)-1] != (Value{Value: f.RdkDefault}) {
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

// Where rdk's own value depends on the type of environment, the module is always told.
func TestTestLogins(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod", "prod")}
	pool := func(attrs map[string]any) parse.Definition {
		return parse.Definition{Kind: "user-pool", Name: "people", File: "people.yaml", Attrs: attrs}
	}
	logins := map[string]any{"test_logins": map[string]any{"tester": map[string]any{}}}
	house := func(v values) parse.Definition {
		return parse.Definition{Kind: "policy/user-pool", Name: "house", File: "house.yaml", Attrs: map[string]any{"defaults": map[string]any{"allow_test_logins": v}}}
	}
	type in = map[string]any
	for name, tt := range map[string]struct {
		defs []parse.Definition
		want in // nil if the module is told nothing
	}{
		"no test logins":               {append(envs, pool(nil)), nil},
		"rdk's own":                    {append(envs, pool(logins)), in{"dev": true, "prod": false}},
		"on in production too":         {append(envs, pool(logins), house(values{"prod": true})), in{"dev": true, "prod": true}},
		"off, and rdk's own elsewhere": {append(envs, pool(logins), house(values{"dev": false})), in{"dev": false, "prod": false}},
		"a default is for production":  {append(envs, pool(logins), house(values{"default": true})), in{"dev": true, "prod": true}},
		"only development":             {[]parse.Definition{envs[0], pool(logins)}, in{"dev": true}},
	} {
		table, ds := Resolve(slices.Clone(tt.defs))
		if len(ds) > 0 {
			t.Fatalf("%s: %+v", name, ds)
		}
		var got in
		for _, s := range table.Of("people") {
			if got = (in{}); s.Name != "allow_test_logins" {
				t.Errorf("%s: %s", name, s.Name)
			}
			for env, v := range s.In {
				got[env] = v.Value
			}
		}
		if diff := cmp.Diff(tt.want, got); diff != "" {
			t.Errorf("%s: %s", name, diff)
		}
	}
	// With no environment, nothing may say that it is on everywhere.
	if table, _ := Resolve([]parse.Definition{pool(logins)}); len(table.Of("people")) != 1 || table.Of("people")[0].Same != nil {
		t.Errorf("%+v", table.Of("people"))
	}
}

func TestResolve(t *testing.T) {
	large := function("f", map[string]any{"size_policy": "large"})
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
		function("f", map[string]any{"size_policy": "large"}), function("g", map[string]any{"memory_mb": 1024}), function("h", map[string]any{}),
		sizes("sizes.yaml", map[string]values{"large": {"default": 384, "prod": 512}})})
	in := table.Of("f")[0].In
	if got, want := in["dev"].Source, (Source{File: "sizes.yaml", Key: "default", Field: "size", Entry: "large"}); got != want {
		t.Errorf("dev: %+v", got)
	}
	if got, want := in["prod"].Source, (Source{File: "sizes.yaml", Key: "prod", Field: "size", Entry: "large"}); got != want {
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
	large := function("thumbnailer", map[string]any{"size_policy": "large"})
	both := map[string]values{"small": {"default": 128}, "large": {"default": 384, "prod": 512}}
	for name, tt := range map[string]struct {
		defs                   []parse.Definition
		code, file, text, hint string
	}{
		"a size that is not defined": {[]parse.Definition{function("thumbnailer", map[string]any{"size_policy": "lareg"}), sizes("sizes.yaml", both)},
			diag.CodeSizeUnknown, "thumbnailer.yaml", `"size_policy" is "lareg", which no policy defines for lambda`, "the sizes for lambda are large and small"},
		"no size at all": {[]parse.Definition{large},
			diag.CodeSizeUnknown, "thumbnailer.yaml", `"size_policy" is "large", and no policy defines any size for lambda`,
			"add a file such as rdk/sizes.yaml:\n  kind: policy/lambda\n  name: sizes\n  description: What each size means\n  sizes:\n    large: { memory_mb: { default: 384, prod: 512 } }"},
		"size and memory_mb": {[]parse.Definition{function("thumbnailer", map[string]any{"size_policy": "large", "memory_mb": 256}), sizes("sizes.yaml", both)},
			diag.CodeSizeWithSetting, "thumbnailer.yaml", `both "size_policy" and "memory_mb" are given`, `keep "size_policy", or keep "memory_mb", which is then the same in every environment`},
		"a type with no value, in a size that nothing uses": {[]parse.Definition{sizes("sizes.yaml", map[string]values{"large": {"prod": 512}})},
			diag.CodeSizeIncomplete, "sizes.yaml", `"sizes.large.memory_mb" has no value for the type dev, which the environment dev has`,
			"add dev, or add default for every type that is not listed"},
		"the name of an environment": {[]parse.Definition{sizes("sizes.yaml", map[string]values{"large": {"default": 384, "prod-eu": 512}})},
			diag.CodePolicyTypeUnknown, "sizes.yaml", `"sizes.large.memory_mb" has the key "prod-eu", which is not a type of environment`,
			"the keys are dev, stage, prod and default. The environment prod-eu has the type prod"},
		"the name of an environment, in a default": {[]parse.Definition{defaults("house.yaml", map[string]values{"timeout_seconds": {"prod-eu": 365}})},
			diag.CodePolicyTypeUnknown, "house.yaml", `"defaults.timeout_seconds" has the key "prod-eu", which is not a type of environment`,
			"the keys are dev, stage, prod and default. The environment prod-eu has the type prod"},
		"one default, twice": {[]parse.Definition{defaults("house.yaml", map[string]values{"timeout_seconds": {"default": 7, "prod": 365}}), defaults("more.yaml", map[string]values{"timeout_seconds": {"prod": 731}})},
			diag.CodeDefaultDuplicate, "more.yaml", `"defaults.timeout_seconds.prod" is also given in house.yaml`, "keep one of the two"},
		"twice": {[]parse.Definition{sizes("sizes.yaml", map[string]values{"large": {"default": 384}}), sizes("more.yaml", map[string]values{"large": {"default": 512}})},
			diag.CodeSizeDuplicate, "sizes.yaml", `the size "large" is also defined in more.yaml`, "keep one of the two"},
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

func bucketDef(name string, attrs map[string]any) parse.Definition {
	return parse.Definition{Kind: "s3-bucket", Name: name, File: name + ".yaml", Attrs: attrs}
}

// files is a policy for buckets, by its blocks.
func files(file string, blocks map[string]any) parse.Definition {
	return parse.Definition{Kind: "policy/s3-bucket", Name: strings.TrimSuffix(file, ".yaml"), File: file, Attrs: blocks}
}

type m = map[string]any

var (
	days     = "remove_after_days"
	versions = "remove_old_versions_after_days"
)

// What a bucket and its folders get, as the design has it: an entry that leaves something
// out means rdk's own value, but under a folder it means what the folder is in.
func TestABucketsSettings(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod", "prod")}
	policy := files("files.yaml", m{
		"retention": m{
			"keep":        m{days: m{"default": "never"}, versions: m{"default": 7, "prod": 30}},
			"year":        m{days: m{"default": 365}},
			"ninety-days": m{days: m{"default": 90}},
			"week":        m{days: m{"default": 7}, versions: m{"default": 1}},
		},
		"storage": m{"archive": m{"class": m{"default": "glacier-instant"}}},
	})
	by := func(retention m) parse.Definition {
		return files("house.yaml", m{"defaults": m{"retention": retention}})
	}
	for name, tt := range map[string]struct {
		attrs    m
		defaults []parse.Definition
		dev      m        // every value in dev
		given    []string // what the module is told
	}{
		"nothing said": {m{}, nil, m{"retention." + days: "never", "retention." + versions: 30, "storage.class": "intelligent-tiering", "lock.mode": "disabled", "lock.days": nil}, nil},
		"its own": {m{"retention_policy": "keep", "storage_policy": "archive"}, nil, m{"retention." + days: "never", "retention." + versions: 7, "storage.class": "glacier-instant", "lock.mode": "disabled", "lock.days": nil},
			[]string{"retention." + days, "retention." + versions, "storage.class"}},
		"an entry that leaves something out": {m{"retention_policy": "year"}, []parse.Definition{by(m{"default": "week"})},
			m{"retention." + days: 365, "retention." + versions: 30, "storage.class": "intelligent-tiering", "lock.mode": "disabled", "lock.days": nil}, []string{"retention." + days}},
		"a default": {m{}, []parse.Definition{by(m{"default": "week"})},
			m{"retention." + days: 7, "retention." + versions: 1, "storage.class": "intelligent-tiering", "lock.mode": "disabled", "lock.days": nil}, []string{"retention." + days, "retention." + versions}},
		"a default for another type": {m{}, []parse.Definition{by(m{"stage": "week"})},
			m{"retention." + days: "never", "retention." + versions: 30, "storage.class": "intelligent-tiering", "lock.mode": "disabled", "lock.days": nil}, nil},
		"a default for some types": {m{}, []parse.Definition{by(m{"prod": "week"})},
			m{"retention." + days: "never", "retention." + versions: 30, "storage.class": "intelligent-tiering", "lock.mode": "disabled", "lock.days": nil}, []string{"retention." + days, "retention." + versions}},
		"folders": {m{"retention_policy": "keep", "folders": m{"a": m{"retention_policy": "week"}, "a/b": m{"retention_policy": "ninety-days"}, "ab": m{"retention_policy": "ninety-days"}}}, nil,
			nil, []string{"folders.a." + days, "folders.a." + versions, "folders.a/b." + days, "folders.ab." + days, "retention." + days, "retention." + versions}},
	} {
		t.Run(name, func(t *testing.T) {
			d := bucketDef("photos", tt.attrs)
			table, _ := Resolve(append(append(slices.Clone(envs), policy, d), tt.defaults...))
			got := m{}
			for _, s := range table.All("photos") {
				if s.Name != "versions" {
					got[s.Name] = s.In["dev"].Value
				}
				for _, e := range envs {
					if why := table.Why(d, s, e.Attrs["type"].(string)); why[0] != s.In[e.Name] {
						t.Errorf("%s: Why says %+v first, and the value is %+v", s.Name, why, s.In[e.Name])
					}
				}
			}
			if tt.dev != nil {
				if diff := cmp.Diff(tt.dev, got); diff != "" {
					t.Error(diff)
				}
			} else if got["folders.a/b."+versions] != 1 || got["folders.ab."+versions] != 7 {
				t.Errorf("a folder does not have what it is in: %v", got)
			}
			var given []string
			for _, s := range table.Of("photos") {
				given = append(given, s.Name)
			}
			if diff := cmp.Diff(tt.given, given); diff != "" {
				t.Errorf("what the module is told:\n%s", diff)
			}
		})
	}
}

func TestVersionsAreADefinitionsOwn(t *testing.T) {
	d := bucketDef("photos", m{"versions": false})
	table, ds := Resolve([]parse.Definition{env("dev", "dev"), d})
	s := table.All("photos")[0]
	if len(ds) != 0 || s.Name != "versions" || s.In["dev"] != (Value{Value: false, Source: Source{File: "photos.yaml"}}) || len(table.Of("photos")) != 0 {
		t.Errorf("%+v, %+v", ds, s)
	}
	if why := table.Why(d, s, "dev"); len(why) != 2 || why[1] != (Value{Value: true}) {
		t.Errorf("%+v", why)
	}
}

// A folder that keeps files longer than what it is in would be told so by nothing in AWS.
func TestAFolderThatKeepsFilesLongerIsRefused(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod", "prod")}
	policy := files("files.yaml", m{"retention": m{
		"week":      m{days: m{"default": 7}},
		"month":     m{days: m{"default": 30}},
		"prod-only": m{days: m{"default": 7, "prod": 8}},
		"keep":      m{days: m{"default": "never"}, versions: m{"default": "never"}},
		"old":       m{versions: m{"default": 31}},
	}})
	const (
		field = "folders.a.retention_policy"
		hint  = "S3 removes them at the shorter time, whatever the folder says. Choose a retention with a shorter "
	)
	for name, tt := range map[string]struct {
		attrs m
		envs  []parse.Definition
		want  []string // summaries
	}{
		"shorter":          {m{"retention_policy": "month", "folders": m{"a": m{"retention_policy": "week"}}}, envs, nil},
		"the same":         {m{"retention_policy": "week", "folders": m{"a": m{"retention_policy": "week"}}}, envs, nil},
		"no limit for all": {m{"folders": m{"a": m{"retention_policy": "week"}}}, envs, nil},
		"longer": {m{"retention_policy": "week", "folders": m{"a": m{"retention_policy": "month"}}}, envs,
			[]string{`"folders.a.retention_policy" is "month", which keeps files for 30 days in dev, and the bucket keeps them for 7 days`}},
		"longer in one environment": {m{"retention_policy": "week", "folders": m{"a": m{"retention_policy": "prod-only"}}}, envs,
			[]string{`"folders.a.retention_policy" is "prod-only", which keeps files for 8 days in prod, and the bucket keeps them for 7 days`}},
		"longer for a type, with no environments": {m{"retention_policy": "week", "folders": m{"a": m{"retention_policy": "prod-only"}}}, nil,
			[]string{`"folders.a.retention_policy" is "prod-only", which keeps files for 8 days in an environment of type prod, and the bucket keeps them for 7 days`}},
		"never": {m{"retention_policy": "week", "folders": m{"a": m{"retention_policy": "keep"}}}, envs,
			[]string{`"folders.a.retention_policy" is "keep", which keeps files for ever in dev, and the bucket keeps them for 7 days`,
				`"folders.a.retention_policy" is "keep", which keeps old versions for ever in dev, and the bucket keeps them for 30 days`}},
		"old versions, against rdk's own": {m{"folders": m{"a": m{"retention_policy": "old"}}}, envs,
			[]string{`"folders.a.retention_policy" is "old", which keeps old versions for 31 days in dev, and the bucket keeps them for 30 days`}},
		"longer than the folder it is in": {m{"folders": m{"a": m{"retention_policy": "week"}, "a/b": m{"retention_policy": "month"}, "ab": m{"retention_policy": "month"}}}, envs,
			[]string{`"folders.a/b.retention_policy" is "month", which keeps files for 30 days in dev, and the folder a keeps them for 7 days`}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := Resolve(append(slices.Clone(tt.envs), policy, bucketDef("photos", tt.attrs)))
			var got []string
			for _, d := range ds {
				got = append(got, d.Summary)
				if d.Code != diag.CodeFolderKeepsLonger || d.File != "photos.yaml" || !strings.HasPrefix(d.Hint, hint) || !strings.Contains(field+"folders.a/b.retention_policy", d.Field) {
					t.Errorf("%+v", d)
				}
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// AWS charges for 90 days in Glacier Instant Retrieval, however short a file's life is.
func TestFilesThatLeaveGlacierEarlyGetAWarning(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod", "prod")}
	policy := files("files.yaml", m{
		"retention": m{
			"days-59":   m{days: m{"default": 59}},
			"days-60":   m{days: m{"default": 60}},
			"days-89":   m{days: m{"default": 89}},
			"dev-only":  m{days: m{"default": "never", "dev": 3}, versions: m{"default": 1}},
			"prod-only": m{days: m{"default": "never", "prod": 3}, versions: m{"default": 1}},
			"old-stay":  m{days: m{"default": 3}, versions: m{"default": "never"}},
		},
		"storage": m{"archive": m{"class": m{"default": "glacier-instant"}}, "tiers": m{"class": m{"default": "intelligent-tiering"}}},
	})
	const (
		text = "files go to glacier-instant on the first day and are gone %s; AWS charges for at least 90 days there"
		hint = "keep them longer, or use intelligent-tiering, which has no such charge"
	)
	for name, tt := range map[string]struct {
		attrs m
		envs  []parse.Definition
		want  []string // field, and when they are gone
	}{
		"kept for ever":                 {m{"storage_policy": "archive"}, envs, nil},
		"with the time as old versions": {m{"storage_policy": "archive", "retention_policy": "days-60"}, envs, nil},
		"even so":                       {m{"storage_policy": "archive", "retention_policy": "days-59"}, envs, []string{"retention_policy: " + strings.Replace(text, "%s", "89 days after they were written in dev", 1)}},
		"without versions":              {m{"storage_policy": "archive", "retention_policy": "days-89", "versions": false}, envs, []string{"retention_policy: " + strings.Replace(text, "%s", "89 days after they were written in dev", 1)}},
		"old versions stay":             {m{"storage_policy": "archive", "retention_policy": "old-stay"}, envs, nil},
		"in one environment":            {m{"storage_policy": "archive", "retention_policy": "prod-only"}, envs, []string{"retention_policy: " + strings.Replace(text, "%s", "4 days after they were written in prod", 1)}},
		"with no environments":          {m{"storage_policy": "archive", "retention_policy": "dev-only"}, nil, []string{"retention_policy: " + strings.Replace(text, "%s", "4 days after they were written in an environment of type dev", 1)}},
		"in the other storage":          {m{"storage_policy": "tiers", "retention_policy": "days-59"}, envs, nil},
		"a folder": {m{"storage_policy": "archive", "folders": m{"a": m{"retention_policy": "days-59"}}}, envs,
			[]string{"folders.a.retention_policy: " + strings.Replace(strings.Replace(text, "%s", "89 days after they were written in dev", 1), "files", "files in the folder a", 1)}},
		"a folder like the rest": {m{"storage_policy": "archive", "retention_policy": "days-59", "folders": m{"a": m{"retention_policy": "days-59"}}}, envs,
			[]string{"retention_policy: " + strings.Replace(text, "%s", "89 days after they were written in dev", 1)}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := Resolve(append(slices.Clone(tt.envs), policy, bucketDef("photos", tt.attrs)))
			var got []string
			for _, d := range ds {
				got = append(got, d.Field+": "+d.Summary)
				if d.Code != diag.CodeGlacierRemovedEarly || !diag.IsWarning(d.Code) || d.File != "photos.yaml" || d.Hint != hint {
					t.Errorf("%+v", d)
				}
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Error(diff)
			}
		})
	}
}

func TestMessagesAboutEntries(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod-eu", "prod")}
	keep := func(file string) parse.Definition {
		return files(file, m{"retention": m{"keep": m{days: m{"default": 90}}}})
	}
	for name, tt := range map[string]struct {
		defs                          []parse.Definition
		code, file, field, text, hint string
	}{
		"not defined": {[]parse.Definition{bucketDef("photos", m{"retention_policy": "kep"}), keep("files.yaml")},
			diag.CodePolicyEntryUnknown, "photos.yaml", "retention_policy", `"retention_policy" is "kep", which no policy defines for s3-bucket`, "the only choice for retention is keep"},
		"not defined, under a folder": {[]parse.Definition{bucketDef("photos", m{"folders": m{"a": m{"retention_policy": "kep"}}}), keep("files.yaml"), files("more.yaml", m{"retention": m{"year": m{days: m{"default": 365}}}})},
			diag.CodePolicyEntryUnknown, "photos.yaml", "folders.a.retention_policy", `"folders.a.retention_policy" is "kep", which no policy defines for s3-bucket`, "the choices for retention are keep and year"},
		"none at all": {[]parse.Definition{bucketDef("photos", m{"storage_policy": "archive"})},
			diag.CodePolicyEntryUnknown, "photos.yaml", "storage_policy", `"storage_policy" is "archive", and no policy defines any storage for s3-bucket`,
			"add a file such as rdk/storage.yaml:\n  kind: policy/s3-bucket\n  name: storage\n  description: What each name for storage means\n  storage:\n    archive: { class: { default: glacier-instant } }"},
		"a default that names none": {[]parse.Definition{keep("files.yaml"), files("house.yaml", m{"defaults": m{"retention": m{"stage": "kep"}}})},
			diag.CodePolicyEntryUnknown, "house.yaml", "defaults.retention.stage", `"defaults.retention.stage" is "kep", which no policy defines for s3-bucket`,
			"the only choice for retention is keep. Or define it under retention, in this policy or in another"},
		"twice": {[]parse.Definition{keep("files.yaml"), keep("more.yaml")},
			diag.CodePolicyEntryDuplicate, "more.yaml", "retention.keep", `the retention "keep" is also defined in files.yaml`, "keep one of the two"},
		"a type with no value": {[]parse.Definition{files("files.yaml", m{"retention": m{"keep": m{days: m{"prod": 90}}}})},
			diag.CodePolicyEntryIncomplete, "files.yaml", "retention.keep." + days, `"retention.keep.remove_after_days" has no value for the type dev, which the environment dev has`,
			"add dev, or add default for every type that is not listed"},
		"the name of an environment": {[]parse.Definition{files("files.yaml", m{"storage": m{"archive": m{"class": m{"default": "glacier-instant", "prod-eu": "intelligent-tiering"}}}})},
			diag.CodePolicyTypeUnknown, "files.yaml", "storage.archive.class.prod-eu", `"storage.archive.class" has the key "prod-eu", which is not a type of environment`,
			"the keys are dev, stage, prod and default. The environment prod-eu has the type prod"},
	} {
		t.Run(name, func(t *testing.T) {
			defs := append(slices.Clone(envs), tt.defs...)
			for range 2 { // in any order
				_, ds := Resolve(defs)
				if len(ds) != 1 {
					t.Fatalf("%d diagnostics: %+v", len(ds), ds)
				}
				if d := ds[0]; d.Code != tt.code || d.File != tt.file || d.Field != tt.field || d.Summary != tt.text || d.Hint != tt.hint {
					t.Errorf("%+v", d)
				}
				slices.Reverse(defs)
			}
		})
	}
}

// A setting that is on or off, from a size, another entry or a default: false is a value,
// and never taken for none. No kind has one that a policy gives yet, so the setting is made
// up, and in a policy of a kind that there is.
func TestOnAndOff(t *testing.T) {
	const name = "protected"
	field := schema.Field{Name: name, Type: schema.BoolType, Sized: true, RdkDefault: true}
	own := item{path: []string{name}, field: field}
	inEntry := item{path: []string{"retention", name}, field: field, entry: "retention"}
	size := func(v values) []parse.Definition {
		return []parse.Definition{{Kind: "policy/lambda", File: "p.yaml", Attrs: m{"sizes": m{"open": m{name: v}}}}}
	}
	entry := func(v values) []parse.Definition {
		return []parse.Definition{files("p.yaml", m{"retention": m{"open": m{name: v}}})}
	}
	byDefault := func(v values) []parse.Definition {
		return []parse.Definition{defaults("p.yaml", map[string]values{name: v})}
	}
	sized, plain, kept := function("f", m{"size_policy": "open"}), function("f", m{}), bucketDef("f", m{"retention_policy": "open"})
	envs := []naming.Environment{{Name: "dev", Type: "dev"}, {Name: "live", Type: "prod"}}
	for title, tt := range map[string]struct {
		d         parse.Definition
		i         item
		policies  []parse.Definition
		dev, live any
		same      any
		given     bool
	}{
		"off in a size":                  {sized, own, size(values{"default": false}), false, false, false, true},
		"off for one type, in a size":    {sized, own, size(values{"default": true, "dev": false}), false, true, nil, true},
		"off in an entry":                {kept, inEntry, entry(values{"default": false}), false, false, false, true},
		"off for one type, in an entry":  {kept, inEntry, entry(values{"default": false, "prod": true}), false, true, nil, true},
		"off by default":                 {plain, own, byDefault(values{"default": false}), false, false, false, true},
		"off by default for one type":    {plain, own, byDefault(values{"dev": false}), false, true, nil, true},
		"off in the size, on by default": {sized, own, append(size(values{"default": false}), byDefault(values{"default": true})...), false, false, false, true},
		"off in the definition":          {function("f", m{name: false}), own, byDefault(values{"default": true}), false, false, false, false},
		"nothing said":                   {plain, own, nil, true, true, true, false},
	} {
		t.Run(title, func(t *testing.T) {
			entries, ds := readEntries(tt.policies, envs)
			byDefault, more := readDefaults(tt.policies, envs)
			if len(ds)+len(more) > 0 {
				t.Fatalf("%+v %+v", ds, more)
			}
			r := rules{entries: entries, defaults: byDefault}
			s := r.setting(tt.d, tt.i, envs)
			if s.In["dev"].Value != tt.dev || s.In["live"].Value != tt.live || s.Same != tt.same || s.given != tt.given {
				t.Errorf("%+v", s)
			}
			table := Table{byResource: map[string][]Setting{"f": {s}}, rules: r}
			for _, e := range envs {
				if why := table.Why(tt.d, s, e.Type); why[0] != s.In[e.Name] {
					t.Errorf("Why says %+v first in %s", why, e.Name)
				}
				want := map[string]map[string]any{}
				if tt.same == nil {
					want["f"] = m{s.Name: s.In[e.Name].Value}
				}
				if diff := cmp.Diff(want, table.Varying(e.Name)); diff != "" {
					t.Errorf("the variables file of %s: %s", e.Name, diff)
				}
			}
			if table.Varies() != (tt.same == nil) || (len(table.Of("f")) > 0) != tt.given {
				t.Errorf("Varies() = %v, Of() = %+v", table.Varies(), table.Of("f"))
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

// A definition must show which of its fields name what a policy has.
func TestFieldsThatNameAPolicysEntryEndInPolicy(t *testing.T) {
	for _, k := range kind.All() {
		var check func(fields []schema.Field)
		check = func(fields []schema.Field) {
			for _, f := range fields {
				names := len(f.Entry) > 0 || f.Name == sizeField
				if names != strings.HasSuffix(f.Name, schema.PolicySuffix) {
					t.Errorf("%s: the field %s names an entry of a policy: %v", k.Name(), f.Name, names)
				}
				check(f.Fields)
				if f.Item != nil {
					check(f.Item.Fields)
				}
			}
		}
		check(k.Schema().Fields)
		check(k.Schema().ConnectionFields)
		check(k.Schema().CallFields)
	}
}

// A kind whose settings a size gives must let a definition ask for one, and a kind
// that has no such setting must not. The module must take what a size gives.
func TestKindsWithSizes(t *testing.T) {
	for _, k := range kind.All() {
		size, asks := k.Schema().Field(sizeField)
		sized := sizedSettings(k.Name())
		if asks != (len(sized) > 0) {
			t.Errorf("%s: it has the field size_policy: %v; the settings that a size gives: %v", k.Name(), asks, sized)
		}
		if !asks {
			continue
		}
		if size.Type != schema.IdentifierType || size.Required {
			t.Errorf("%s: the field size_policy is %+v", k.Name(), size)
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
			var value any = 12345
			if f.Type == schema.BoolType {
				value = f.RdkDefault != true // the other one
			}
			given, err := m.ModuleCall(read(t, k, map[string]any{"name": "x", "description": "x", f.Name: value}))
			if err != nil {
				t.Fatal(err)
			}
			if given[f.Name] != value {
				t.Errorf("%s: %s: the module gets %v, want the definition's %v", k.Name(), f.Name, given[f.Name], value)
			}
			left, err := m.ModuleCall(read(t, k, map[string]any{"name": "x", "description": "x"}))
			if err != nil {
				t.Fatal(err)
			}
			if v, ok := left[f.Name]; ok && v != f.RdkDefault {
				t.Errorf("%s: %s: rdk's own default is %v and the module gets %v", k.Name(), f.Name, f.RdkDefault, v)
			}
		}
	}
}

// read is what rdk apply does for a kind that needs a file: an API with one call, or steps.
func read(t *testing.T, k kind.Kind, attrs map[string]any) map[string]any {
	t.Helper()
	r, ok := k.(kind.DocumentReader)
	if !ok {
		return attrs
	}
	text := []byte(`{"openapi": "3.1.0", "info": {"title": "t", "version": "1"}, "x-rdk-function": "api", "security": [{"aws": []}],
"components": {"securitySchemes": {"aws": {"type": "http", "scheme": "aws4-hmac-sha256", "x-rdk-auth": "iam"}}},
"paths": {"/a": {"get": {"operationId": "a", "responses": {"200": {"description": "d"}}}}}}`)
	if k.Name() == "stepfunction" {
		text = []byte("StartAt: Done\nStates: { Done: { Type: Succeed } }\n")
	}
	out, ds := r.WithDocument(attrs, text)
	if len(ds) > 0 {
		t.Fatalf("%s: %v", k.Name(), ds)
	}
	return out
}

// What a policy says can be compared with rdk's own value, whichever part of it says so.
func TestGoverns(t *testing.T) {
	for _, tc := range []struct {
		kind string
		path []string
		want any // rdk's own value
		ok   bool
	}{
		{"policy/lambda", []string{"defaults", "timeout_seconds"}, 10, true},
		{"policy/logs", []string{"logs", "brief", "keep_days"}, 30, true},
		{"policy/logs", []string{"defaults", "log"}, nil, true},
		{"policy/traces", []string{"traces", "never", "record"}, true, true},
		{"policy/lambda", []string{"sizes", "large", "memory_mb"}, 128, true},
		{"policy/lambda", []string{"versions_kept"}, 10, true},
		{"policy/lambda", []string{"defaults", "alarm"}, nil, true}, // it names an entry
		{"policy/lambda", []string{"alarms", "patient", "errors"}, 1, true},
		{"policy/alarms", []string{"send"}, true, true},
		{"policy/alarms", []string{"places", "on-call", "topic"}, nil, true},
		{"policy/audit", []string{"wait_seconds"}, 120, true},
		{"policy/audit", []string{"when_unanswered"}, "stop", true},
		{"policy/audit", []string{"places", "compliance", "address"}, nil, true},
		{"policy/lambda", []string{"defaults"}, nil, false},
		{"policy/lambda", []string{"description"}, nil, false},
		{"policy/data-classification", []string{"classifications", "internal", "regions"}, nil, false},
	} {
		f, ok := Governs(tc.kind, tc.path)
		if ok != tc.ok || Default(f, "prod") != tc.want {
			t.Errorf("%s %v: %v, %v, want %v, %v", tc.kind, tc.path, ok, Default(f, "prod"), tc.ok, tc.want)
		}
	}
}
