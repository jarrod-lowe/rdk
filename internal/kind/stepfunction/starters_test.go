package stepfunction

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func startedBy(starters ...map[string]any) map[string]any {
	return map[string]any{startersField: starters}
}

func TestMistakesWithStarters(t *testing.T) {
	const billing = "arn:aws:iam::${account}:role/billing"
	for name, c := range map[string]struct {
		attrs       map[string]any
		field, says string
	}{
		"none":        {startedBy(map[string]any{}), "starters[0]", "names nothing"},
		"two in one":  {startedBy(map[string]any{"rule": "a"}, map[string]any{"rule": "b", "role": billing}), "starters[1]", "a rule and a role"},
		"twice":       {startedBy(map[string]any{"role": billing}, map[string]any{"rule": "a"}, map[string]any{"role": billing}), "starters[2].role", "so is starters[0]"},
		"another way": {startedBy(map[string]any{"rule": "a"}, map[string]any{"rule": "default/a"}), "starters[1].rule", "so is starters[0]"},
		"in some environments": {startedBy(map[string]any{"rule": schema.ByType{"default": "a", "prod": "b"}}, map[string]any{"rule": schema.ByType{"default": "c", "prod": "b"}}),
			"starters[1].rule", "in environments of the type prod"},
		"one of them everywhere": {startedBy(map[string]any{"rule": schema.ByType{"default": "a", "prod": "b"}}, map[string]any{"rule": "b"}), "starters[1].rule", "type prod"},
	} {
		if err := checkStarters(c.attrs); err == nil || err.Code != diag.CodeStepsStarter || err.Field != c.field || !strings.Contains(err.Summary, c.says) || err.Hint == "" {
			t.Errorf("%s: %+v", name, err)
		}
	}
	for name, attrs := range map[string]map[string]any{
		"none at all":    {},
		"a rule of each": startedBy(map[string]any{"rule": "a"}, map[string]any{"rule": "mail/a"}, map[string]any{"role": billing}),
		"never together": startedBy(map[string]any{"rule": schema.ByType{"dev": "a"}}, map[string]any{"rule": schema.ByType{"prod": "a"}}),
	} {
		if err := checkStarters(attrs); err != nil {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// The name of a role is the rule's or role's, so that another order of the list makes no other roles.
func TestTheNamesOfStartersRoles(t *testing.T) {
	prod := naming.Environment{Name: "prod", Type: "prod", Account: "123456789012", Region: "ap-southeast-2"}
	of := func(env naming.Environment, attrs map[string]any) []string {
		needs, err := starterNeeds(attrs, env)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for i, n := range needs {
			if n.Input != StartersOf(attrs)[i].NameInput() || n.Shape.MaxLength != 64 || !strings.HasPrefix(n.Qualifier, "starter-") {
				t.Errorf("%+v", n)
			}
			out = append(out, n.Qualifier)
		}
		return out
	}
	a, b := map[string]any{"rule": schema.ByType{"default": "test", "prod": "closed"}}, map[string]any{"role": "arn:aws:iam::123456789012:role/a"}
	one, other := of(prod, startedBy(a, b)), of(prod, startedBy(b, a))
	if one[0] != other[1] || one[1] != other[0] || one[0] == one[1] {
		t.Errorf("%v, %v", one, other)
	}
	if dev := of(naming.Environment{Name: "dev", Type: "dev", Account: "123456789012"}, startedBy(a, b)); dev[0] == one[0] || dev[1] != one[1] {
		t.Errorf("%v, %v", one, dev)
	}
	if got := New().EntryNames(startedBy(a, b)); !slices.Equal(got, []string{"starter/0", "starter/1"}) {
		t.Errorf("%v", got)
	}
}
