package classification

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// source is a definition of external-policies with the policies that it brings.
func source(name string, policies ...parse.Definition) parse.Definition {
	d := parse.Definition{Kind: "external-policies", Name: name, File: name + ".yaml", Attrs: m{"name": name}}
	for _, p := range policies {
		p.File, p.From = "rdk-fetched/"+name+"/"+p.File, parse.Source{Name: name, Version: "v1.2.0"}
		d.Shared = append(d.Shared, p)
	}
	return d
}

func project(name, level string) parse.Definition {
	return data(name, m{"findings": m{"not_classified": level}})
}

func forKind(name, kind, level string) parse.Definition {
	return data(name, m{"findings_by_kind": m{kind: m{"not_classified": level}}})
}

func TestSharedClassificationsCount(t *testing.T) {
	house := source("house", data("ours", classes("internal", "protected")))
	table, ds := Resolve([]parse.Definition{house, data("more", classes("health")),
		resource("s3-bucket", "files", "protected"), resource("lambda", "api", "health")})
	if len(ds) > 0 {
		t.Fatal(said(ds))
	}
	from := map[string]Class{}
	for _, c := range table.Classes() {
		from[c.Name] = c
	}
	shared := settings.Shared{Policy: "house/ours", Version: "v1.2.0"}
	if c := from["protected"]; c.File != "rdk-fetched/house/ours.yaml" || c.Shared != shared || c.Description != "What protected is" {
		t.Errorf("%+v", c)
	}
	if c := from["health"]; c.File != "more.yaml" || c.Shared != (settings.Shared{}) || len(from) != 3 {
		t.Errorf("%+v of %+v", c, from)
	}
	if table.Of("files") != "protected" || table.Of("api") != "health" {
		t.Errorf("%+v", table)
	}
	// They are enough to make the project one that has some.
	_, ds = Resolve([]parse.Definition{house, resource("s3-bucket", "files", "")})
	if got := said(ds); !slices.Equal(got, []string{"not-classified error files.yaml data_classification"}) || !strings.Contains(ds[0].Hint, "internal and protected") {
		t.Errorf("%+v", ds)
	}
}

func TestMistakesWithSharedPolicies(t *testing.T) {
	bucket := resource("s3-bucket", "files", "protected")
	ours := data("ours", classes("protected"))
	for name, tc := range map[string]struct {
		defs []parse.Definition
		want string
		says []string
	}{
		"the same name as a shared one": {[]parse.Definition{data("a", classes("protected")), source("house", ours), bucket},
			"policy-entry-duplicate error a.yaml classifications.protected",
			[]string{`the classification "protected" is also defined in house/ours v1.2.0 at rdk-fetched/house/ours.yaml`, "give this one another name"}},
		"the same name in two sources": {[]parse.Definition{source("house", ours), source("acme", ours), bucket},
			"policy-entry-duplicate error rdk-fetched/house/ours.yaml classifications.protected",
			[]string{"is defined in house/ours v1.2.0 at rdk-fetched/house/ours.yaml, and also in acme/ours v1.2.0 at rdk-fetched/acme/ours.yaml", "take only one of the two sources"}},
		"a level in two sources": {[]parse.Definition{ours, bucket, source("house", project("strict", "error")), source("acme", project("lax", "ignore"))},
			"finding-level-duplicate error rdk-fetched/house/strict.yaml findings.not_classified",
			[]string{"acme/lax v1.2.0 at rdk-fetched/acme/lax.yaml and house/strict v1.2.0 at rdk-fetched/house/strict.yaml", "in a policy of this repository's own"}},
		"the same level in two sources": {[]parse.Definition{ours, bucket, source("house", forKind("strict", "cdn", "ignore")), source("acme", forKind("lax", "cdn", "ignore"))},
			"finding-level-duplicate error rdk-fetched/house/strict.yaml findings_by_kind.cdn.not_classified", nil},
		"an own level for another scope does not decide": {[]parse.Definition{ours, bucket, forKind("mine", "lambda", "error"), source("house", project("strict", "error")), source("acme", project("lax", "ignore"))},
			"finding-level-duplicate error rdk-fetched/house/strict.yaml findings.not_classified", nil},
	} {
		t.Run(name, func(t *testing.T) {
			for range 2 { // in either order
				_, ds := Resolve(tc.defs)
				if got := said(ds); !slices.Equal(got, []string{tc.want}) {
					t.Fatalf("got %q, want %q", got, tc.want)
				}
				for _, says := range tc.says {
					if !strings.Contains(ds[0].Summary+"\n"+ds[0].Hint, says) {
						t.Errorf("%q does not say %q", ds[0].Summary+"\n"+ds[0].Hint, says)
					}
				}
				slices.Reverse(tc.defs)
			}
		})
	}
}

// The narrowest scope holds, whoever set it. For the same scope the project's own comes first.
func TestTheLevelWithSharedOnes(t *testing.T) {
	for name, tc := range map[string]struct {
		own, shared []parse.Definition
		want        string
		from        string // the file of the level that holds
		replaced    []string
	}{
		"only shared":          {nil, []parse.Definition{project("s", "warning")}, "warning", "rdk-fetched/house/s.yaml", nil},
		"the project, by both": {[]parse.Definition{project("o", "warning")}, []parse.Definition{project("s", "ignore")}, "warning", "o.yaml", []string{"ignore warning"}},
		"the same by both":     {[]parse.Definition{project("o", "warning")}, []parse.Definition{project("s", "warning")}, "warning", "o.yaml", nil},
		"the kind, by both":    {[]parse.Definition{forKind("o", "s3-bucket", "error")}, []parse.Definition{forKind("s", "s3-bucket", "ignore")}, "error", "o.yaml", []string{"ignore error"}},
		"a shared kind over the own project": {[]parse.Definition{project("o", "ignore")}, []parse.Definition{forKind("s", "s3-bucket", "error")},
			"error", "rdk-fetched/house/s.yaml", nil},
		"an own kind over the shared project": {[]parse.Definition{forKind("o", "s3-bucket", "ignore")}, []parse.Definition{project("s", "error")}, "ignore", "o.yaml", nil},
		"an own exception over both": {[]parse.Definition{data("o", m{"exceptions": []m{exception("files", "warning")}})},
			[]parse.Definition{project("s", "error"), forKind("k", "s3-bucket", "error")}, "warning", "o.yaml", nil},
	} {
		t.Run(name, func(t *testing.T) {
			table, ds := Resolve(append(slices.Clone(tc.own), data("one", classes("protected")), resource("s3-bucket", "files", ""), source("house", tc.shared...)))
			if wrong := Mistakes(ds); len(wrong) > 0 {
				t.Fatal(said(wrong))
			}
			if l := table.Resources()[0].Level; l.Level != tc.want || l.File != tc.from {
				t.Errorf("%+v", l)
			}
			var replaced []string
			for _, r := range table.Replaced() {
				replaced = append(replaced, r.Shared.Level+" "+r.Own.Level)
			}
			if !slices.Equal(replaced, tc.replaced) {
				t.Errorf("%+v", replaced)
			}
			for _, r := range table.Replaced() {
				if slices.Contains(table.Levels(), r.Shared) {
					t.Errorf("%+v does not hold", r.Shared)
				}
			}
		})
	}
	// The project's own level decides between two sources.
	table, ds := Resolve([]parse.Definition{data("one", classes("protected")), resource("s3-bucket", "files", ""), project("o", "ignore"),
		source("house", project("s", "error")), source("acme", project("s", "warning"))})
	if len(ds) > 0 || len(table.Replaced()) != 2 {
		t.Errorf("%v, %+v", said(ds), table.Replaced())
	}
}

// Who takes a source did not write its levels, so without classifications they are no mistake.
func TestSharedLevelsInAProjectWithoutClassifications(t *testing.T) {
	table, ds := Resolve([]parse.Definition{resource("s3-bucket", "files", ""), source("house", project("s", "error")), source("acme", project("s", "ignore"))})
	if len(ds) > 0 || table.Any() || len(table.Levels()) > 0 {
		t.Errorf("%v, %+v", said(ds), table)
	}
	// Its own are, even so.
	_, ds = Resolve([]parse.Definition{resource("s3-bucket", "files", ""), source("house", project("s", "error")), project("o", "ignore")})
	if got := said(ds); !slices.Equal(got, []string{"finding-level-unused error o.yaml findings.not_classified"}) {
		t.Errorf("%q", got)
	}
}

func TestASourceIsCheckedByItself(t *testing.T) {
	ours := data("ours", classes("protected"))
	for name, tc := range map[string]struct {
		policies []parse.Definition
		want     []string
		says     string
	}{
		"classifications":              {[]parse.Definition{ours}, nil, ""},
		"only levels":                  {[]parse.Definition{project("s", "warning"), forKind("k", "cdn", "ignore")}, nil, ""},
		"both":                         {[]parse.Definition{ours, project("s", "warning")}, nil, ""},
		"something else":               {[]parse.Definition{{Kind: "policy/lambda", Name: "x", File: "x.yaml", Attrs: m{}}}, nil, ""},
		"an exception":                 {[]parse.Definition{ours, data("s", m{"exceptions": []m{exception("files", "ignore")}})}, []string{"fetched-unusable error rdk-fetched/house/s.yaml exceptions"}, "names a resource"},
		"the same name twice":          {[]parse.Definition{ours, data("s", classes("protected"))}, []string{"policy-entry-duplicate error rdk-fetched/house/s.yaml classifications.protected"}, "keep one of the two"},
		"a level twice":                {[]parse.Definition{project("r", "error"), project("s", "error")}, []string{"finding-level-duplicate error rdk-fetched/house/s.yaml findings.not_classified"}, "keep one of the two"},
		"a level for no kind":          {[]parse.Definition{forKind("s", "lamda", "error")}, []string{"finding-level-unused error rdk-fetched/house/s.yaml findings_by_kind.lamda.not_classified"}, `did you mean "lambda"`},
		"a level for one with no data": {[]parse.Definition{forKind("s", "schedule", "error")}, []string{"finding-level-unused error rdk-fetched/house/s.yaml findings_by_kind.schedule.not_classified"}, "handles no data"},
	} {
		t.Run(name, func(t *testing.T) {
			d := source("house", tc.policies...)
			ds := CheckShared(d.Shared)
			if got := said(ds); !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if len(ds) > 0 && !strings.Contains(ds[0].Summary+ds[0].Hint, tc.says) {
				t.Errorf("%+v does not say %q", ds[0], tc.says)
			}
			// It is the same where a project takes the source.
			if _, ds := Resolve([]parse.Definition{d, resource("s3-bucket", "files", "")}); len(tc.want) > 0 && !slices.Contains(said(ds), tc.want[0]) {
				t.Errorf("%q", said(ds))
			}
			// And the owner can run rdk apply in the repository of the source, where the policies are its own.
			own := append([]parse.Definition{{Kind: "config", Name: "rules", File: "config.yaml"}}, tc.policies...)
			if _, ds := Resolve(own); len(ds) != len(tc.want) {
				t.Errorf("in its own repository: %q", said(ds))
			}
		})
	}
}
