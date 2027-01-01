package classification

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/parse"
)

// upgrades is classifications by name, with what each can become. Those that end in + may be public.
func upgrades(can map[string][]string) m {
	out := m{}
	for name, to := range can {
		class := m{"description": "What it is"}
		if to != nil {
			class["can_become"] = to
		}
		if plain, public := strings.CutSuffix(name, "+"); public {
			name, class["may_be_public"] = plain, true
		}
		out[name] = class
	}
	return m{"classifications": out}
}

func TestUpgradesFollowOn(t *testing.T) {
	table, ds := Resolve([]parse.Definition{data("one", upgrades(map[string][]string{
		"public+": {"internal"}, "internal": {"protected", "payment"}, "protected": {"both"}, "payment": {"both"}, "both": nil, "apart": nil}))})
	if len(ds) > 0 {
		t.Fatal(said(ds))
	}
	for from, to := range map[string][]string{
		"public":    {"public", "internal", "protected", "payment", "both"},
		"internal":  {"internal", "protected", "payment", "both"},
		"protected": {"protected", "both"},
		"both":      {"both"},
		"apart":     {"apart"},
	} {
		for _, other := range slices.Sorted(maps.Keys(table.classes)) {
			if got, want := table.canBecome(from, other), slices.Contains(to, other); got != want {
				t.Errorf("%s to %s: %v, want %v", from, other, got, want)
			}
		}
	}
}

// A hint proposes no upgrade that would be refused.
func TestWhichUpgradesAreProposed(t *testing.T) {
	table, _ := Resolve([]parse.Definition{data("one", upgrades(map[string][]string{"public+": {"internal"}, "internal": {"protected"}, "protected": nil, "health": nil}))})
	for pair, want := range map[[2]string]bool{{"protected", "internal"}: false, {"protected", "public"}: false, {"health", "public"}: false, {"health", "protected"}: true, {"protected", "health"}: true} {
		if got := table.mayUpgrade(pair[0], pair[1]); got != want {
			t.Errorf("%v: %v, want %v", pair, got, want)
		}
	}
}

func TestMistakesInUpgrades(t *testing.T) {
	one := func(can map[string][]string) []parse.Definition {
		return []parse.Definition{data("one", upgrades(can))}
	}
	const circle = "upgrade-circle error one.yaml classifications."
	for name, tc := range map[string]struct {
		defs []parse.Definition
		want []string
		says []string // of the first
	}{
		"an unknown name": {one(map[string][]string{"internal": {"protectd"}, "protected": nil}),
			[]string{"policy-entry-unknown error one.yaml classifications.internal.can_become"}, []string{`did you mean "protected"?`, "it can name protected"}},
		"the only one": {one(map[string][]string{"internal": {"protected"}}),
			[]string{"policy-entry-unknown error one.yaml classifications.internal.can_become"}, []string{"remove it"}},
		"itself": {one(map[string][]string{"internal": {"internal"}}), []string{circle + "internal.can_become"}, []string{"internal can become internal"}},
		"two":    {one(map[string][]string{"a": {"b"}, "b": {"a"}}), []string{circle + "a.can_become"}, []string{"a can become b can become a"}},
		"three, once": {one(map[string][]string{"a": {"b"}, "b": {"c"}, "c": {"a"}, "d": {"a"}}),
			[]string{circle + "a.can_become"}, nil},
		"two circles": {one(map[string][]string{"a": {"b"}, "b": {"a"}, "x": {"y"}, "y": {"x"}}),
			[]string{circle + "a.can_become", circle + "x.can_become"}, nil},
		"to one that may be public": {one(map[string][]string{"internal": {"public"}, "public+": nil}),
			[]string{"upgrade-loosens error one.yaml classifications.internal.can_become"}, []string{"public has may_be_public: true, and internal has not"}},
		"a shared one to the project's": {[]parse.Definition{source("house", data("ours", upgrades(map[string][]string{"internal": {"mine"}, "protected": nil}))), data("a", upgrades(map[string][]string{"mine": nil}))},
			[]string{"upgrade-other-source error rdk-fetched/house/ours.yaml classifications.internal.can_become"}, []string{"which is in a.yaml", "it can name protected"}},
		"a shared one to another source's": {[]parse.Definition{source("house", data("ours", upgrades(map[string][]string{"internal": {"theirs"}}))), source("acme", data("ours", upgrades(map[string][]string{"theirs": nil})))},
			[]string{"upgrade-other-source error rdk-fetched/house/ours.yaml classifications.internal.can_become"}, nil},
		"the project's to a shared one": {[]parse.Definition{source("house", data("ours", upgrades(map[string][]string{"protected": nil}))), data("a", upgrades(map[string][]string{"mine": {"protected"}}))}, nil, nil},
		"two files of one source":       {[]parse.Definition{source("house", data("a", upgrades(map[string][]string{"internal": {"protected"}})), data("b", upgrades(map[string][]string{"protected": nil})))}, nil, nil},
		"the same rules":                {one(map[string][]string{"open+": {"public"}, "public+": nil}), nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := Resolve(tc.defs)
			if got := said(ds); !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if len(Mistakes(ds)) != len(ds) {
				t.Error("it is taken for a finding")
			}
			for _, says := range tc.says {
				if !strings.Contains(ds[0].Summary+"\n"+ds[0].Hint, says) {
					t.Errorf("%q does not say %q", ds[0].Summary+"\n"+ds[0].Hint, says)
				}
			}
		})
	}
}

// A source is checked by itself, too, where a name of a project that takes it is unknown.
func TestUpgradesOfASourceByItself(t *testing.T) {
	policies := source("house", data("ours", upgrades(map[string][]string{"internal": {"mine"}, "public+": {"internal"}}))).Shared
	if got := said(CheckShared(policies)); !slices.Equal(got, []string{"policy-entry-unknown error rdk-fetched/house/ours.yaml classifications.internal.can_become"}) {
		t.Errorf("%q", got)
	}
}
