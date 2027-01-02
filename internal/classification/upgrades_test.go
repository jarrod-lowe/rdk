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
		class := m{"description": "What it is", "regions": "anywhere"}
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

// What each rule of a classification lets an upgrade lead to, and what a message says of the rest. Nothing is never
// stricter than something.
func TestAnUpgradeLoosensNoRule(t *testing.T) {
	sydney, both := []string{"ap-southeast-2"}, []string{"ap-southeast-4", "ap-southeast-2"}
	for name, tc := range map[string]struct {
		from, to m
		how      string // empty if it is right
	}{
		"the same Regions":      {m{"regions": both}, m{"regions": both}, ""},
		"fewer Regions":         {m{"regions": both}, m{"regions": sydney}, ""},
		"from anywhere":         {m{"regions": "anywhere"}, m{"regions": sydney}, ""},
		"more Regions":          {m{"regions": sydney}, m{"regions": both}, "b may be in ap-southeast-4, and a may not"},
		"other Regions":         {m{"regions": sydney}, m{"regions": []string{"eu-west-1", "us-west-2"}}, "b may be in eu-west-1 and us-west-2, and a may not"},
		"to anywhere":           {m{"regions": both}, m{"regions": "anywhere"}, "b may be anywhere, and a only in ap-southeast-2 and ap-southeast-4"},
		"encryption, new":       {m{}, m{"encryption": "aws-key"}, ""},
		"encryption, the same":  {m{"encryption": "aws-key"}, m{"encryption": "aws-key"}, ""},
		"encryption, stronger":  {m{"encryption": "aws-key"}, m{"encryption": "own-key"}, ""},
		"encryption, weaker":    {m{"encryption": "own-key"}, m{"encryption": "aws-key"}, "a has encryption: own-key, and b has aws-key"},
		"encryption, lost":      {m{"encryption": "aws-key"}, m{}, "a has encryption: aws-key, and b has none"},
		"TLS, new":              {m{}, m{"minimum_tls": "1.2"}, ""},
		"TLS, newer":            {m{"minimum_tls": "1.2"}, m{"minimum_tls": "1.3"}, ""},
		"TLS, older":            {m{"minimum_tls": "1.3"}, m{"minimum_tls": "1.2"}, `a has minimum_tls: "1.3", and b has 1.2`},
		"TLS, lost":             {m{"minimum_tls": "1.2"}, m{}, `a has minimum_tls: "1.2", and b has none`},
		"logs, new":             {m{}, m{"maximum_log_retention_days": 30}, ""},
		"logs, for a shorter":   {m{"maximum_log_retention_days": 30}, m{"maximum_log_retention_days": 1}, ""},
		"logs, for longer":      {m{"maximum_log_retention_days": 1}, m{"maximum_log_retention_days": 30}, "the logs of b may be kept for 30 days, and those of a for 1"},
		"logs, with no maximum": {m{"maximum_log_retention_days": 30}, m{}, "a has maximum_log_retention_days: 30, and b has none"},
		"traces, new":           {m{}, m{"maximum_trace_retention_days": 30}, ""},
		"traces, for longer":    {m{"maximum_trace_retention_days": 7}, m{"maximum_trace_retention_days": 30}, "the traces of b may be kept for 30 days, and those of a for 7"},
		"traces, no maximum":    {m{"maximum_trace_retention_days": 7}, m{}, "a has maximum_trace_retention_days: 7, and b has none"},
	} {
		t.Run(name, func(t *testing.T) {
			from, to := m{"description": "d", "regions": "anywhere", "can_become": []string{"b"}}, m{"description": "d", "regions": "anywhere"}
			maps.Copy(from, tc.from)
			maps.Copy(to, tc.to)
			table, ds := Resolve([]parse.Definition{data("one", m{"classifications": m{"a": from, "b": to}})})
			if tc.how == "" {
				if len(ds) > 0 {
					t.Errorf("%+v", ds)
				}
				return
			}
			if got := said(ds); !slices.Equal(got, []string{"upgrade-loosens error one.yaml classifications.a.can_become"}) || !strings.Contains(ds[0].Summary, tc.how) {
				t.Errorf("%+v, want %s", ds, tc.how)
			}
			if table.mayUpgrade("a", "b") {
				t.Error("a hint would propose it")
			}
		})
	}
}
