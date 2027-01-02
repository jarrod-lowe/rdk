package settings

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func TestTheLevelOfAFinding(t *testing.T) {
	levels := func(file, level string) parse.Definition {
		return parse.Definition{Kind: "policy/event-bus", Name: strings.TrimSuffix(file, ".yaml"), File: file,
			Attrs: map[string]any{"findings": map[string]any{eventbus.RoleEverywhere: level}}}
	}
	from := func(name, level string) parse.Definition { return source(name, "v1", levels("buses.yaml", level)) }
	for name, c := range map[string]struct {
		defs        []parse.Definition
		level, code string
	}{
		"rdk's own":                 {nil, "warning", ""},
		"the project's":             {[]parse.Definition{levels("a.yaml", "error")}, "error", ""},
		"a shared one":              {[]parse.Definition{from("house", "ignore")}, "ignore", ""},
		"the project's over shared": {[]parse.Definition{levels("a.yaml", "error"), from("house", "ignore")}, "error", ""},
		"twice":                     {[]parse.Definition{levels("a.yaml", "error"), levels("b.yaml", "error")}, "", diag.CodeFindingLevelDuplicate},
		"in two sources":            {[]parse.Definition{from("one", "error"), from("two", "ignore")}, "", diag.CodeFindingLevelDuplicate},
		// The project's own decides, so it does not matter that they differ.
		"in two sources and here": {[]parse.Definition{levels("a.yaml", "warning"), from("one", "error"), from("two", "ignore")}, "warning", ""},
	} {
		given, ds := Resolve(c.defs)
		if c.code != "" {
			if len(ds) != 1 || ds[0].Code != c.code || ds[0].Field != "findings."+eventbus.RoleEverywhere || ds[0].Hint == "" {
				t.Errorf("%s: %+v", name, ds)
			}
			continue
		}
		if len(ds) > 0 {
			t.Errorf("%s: %+v", name, ds)
		}
		if got := given.FindingLevel(eventbus.Name, eventbus.RoleEverywhere); got != c.level {
			t.Errorf("%s: %s, want %s", name, got, c.level)
		}
	}
}
