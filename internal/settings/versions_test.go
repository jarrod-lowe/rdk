package settings

import (
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func versionsPolicy(file string, kept values) parse.Definition {
	return parse.Definition{Kind: "policy/lambda", Name: file, File: file, Attrs: m{lambda.VersionsKept: kept}}
}

// How many versions are kept is the same for every function, and is for the pipeline: no module is told.
func TestHowManyVersionsAreKept(t *testing.T) {
	defs := []parse.Definition{env("dev", "dev"), env("prod-eu", "prod"), function("api", m{})}
	table, ds := Resolve(defs)
	if got := table.ForAll(lambda.Name, lambda.VersionsKept, "prod"); len(ds) > 0 || got != (Value{Value: 10}) {
		t.Errorf("with no policy: %+v %+v", got, ds)
	}
	table, ds = Resolve(append(slices.Clone(defs), versionsPolicy("a.yaml", values{"prod": 20}), versionsPolicy("b.yaml", values{"default": 5})))
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	for typ, want := range map[string]Value{
		"prod":  {Value: 20, Source: Source{File: "a.yaml", Key: "prod"}},
		"stage": {Value: 5, Source: Source{File: "b.yaml", Key: "default"}},
	} {
		if got := table.ForAll(lambda.Name, lambda.VersionsKept, typ); got != want {
			t.Errorf("%s: %+v", typ, got)
		}
	}
	if table.Varies() || len(table.Of("api")) > 0 {
		t.Errorf("the module is told %+v", table.Of("api"))
	}
	all := table.All("api")
	if s := all[slices.IndexFunc(all, func(s Setting) bool { return s.Name == lambda.VersionsKept })]; s.Name != lambda.VersionsKept || s.In["prod-eu"].Value != 20 || table.Why(defs[2], s, "dev")[0].Value != 5 {
		t.Errorf("rdk explain gets %+v", s)
	}
}

// A type that no policy names gets rdk's own number, as for a default.
func TestAPolicyForVersionsNeedsNoValueForEveryType(t *testing.T) {
	table, ds := Resolve([]parse.Definition{env("dev", "dev"), function("api", m{}), versionsPolicy("a.yaml", values{"prod": 20})})
	if got := table.ForAll(lambda.Name, lambda.VersionsKept, "dev"); len(ds) > 0 || got.Value != 10 {
		t.Errorf("%+v %+v", got, ds)
	}
}

func TestAPolicyForVersionsThatIsWrong(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod-eu", "prod")}
	shared := func(source string) parse.Definition {
		d := versionsPolicy("rdk-fetched/"+source+"/functions.yaml", values{"default": 5})
		d.From = parse.Source{Name: source, Version: "v1.0.0"}
		return parse.Definition{Kind: "external-policies", Name: source, File: source + ".yaml", Shared: []parse.Definition{d}}
	}
	for name, tt := range map[string]struct {
		defs              []parse.Definition
		code, file, field string
	}{
		"twice":                      {[]parse.Definition{versionsPolicy("a.yaml", values{"dev": 3}), versionsPolicy("b.yaml", values{"dev": 4})}, diag.CodeDefaultDuplicate, "b.yaml", "versions_kept.dev"},
		"the name of an environment": {[]parse.Definition{versionsPolicy("a.yaml", values{"prod-eu": 3})}, diag.CodePolicyTypeUnknown, "a.yaml", "versions_kept.prod-eu"},
		"in two sources":             {[]parse.Definition{shared("one"), shared("two")}, diag.CodeDefaultDuplicate, "rdk-fetched/two/functions.yaml", "versions_kept"},
	} {
		_, ds := Resolve(append(slices.Clone(envs), tt.defs...))
		if len(ds) != 1 || ds[0].Code != tt.code || ds[0].File != tt.file || ds[0].Field != tt.field {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}
