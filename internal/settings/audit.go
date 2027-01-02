package settings

import (
	"slices"

	"github.com/jarrod-lowe/rdk/internal/kind/policy"
)

// Audit is what policies say of the audit report (DD-88), in environments of one type. Of each, the first value holds,
// and the others are those that it is in place of: the repository's own comes before a shared one.
type Audit struct {
	// Address is where reports go. Without any, nothing is sent.
	Address []Value
	// Wait is how many seconds the pipeline waits for a decision, and Unanswered what it does without one. Each
	// ends with rdk's own value.
	Wait, Unanswered []Value
}

// Audit is what holds in environments of one type.
func (t Table) Audit(typ string) Audit {
	whole, place, _ := policy.Whole(policy.Audit)
	says := func(name string) []Value {
		f := fieldIn(whole, name)
		return append(t.rules.defaultsOf([]string{policy.Audit}, name, typ), Value{Value: rdks(f, typ)})
	}
	out := Audit{Wait: says(policy.AuditWait), Unanswered: says(policy.AuditUnanswered)}
	for _, chosen := range t.rules.defaultsOf([]string{policy.Audit}, place.EntryBlock(), typ) {
		name, _ := chosen.Value.(string)
		v, ok := t.rules.entries[policy.Audit][place.EntryBlock()][name].settings[policy.AuditAddress].in(typ)
		if !ok {
			continue // Resolve has said so
		}
		v.Source.Chosen, v.Source.ChosenShared = chosen.Source.File, chosen.Source.Shared
		out.Address = append(out.Address, v)
	}
	return out
}

// InPlaceOfShared is the shared place that the one of the repository's own choice is in place of, and false if there is
// none, or both are the same place.
func (a Audit) InPlaceOfShared() (Value, bool) {
	if len(a.Address) == 0 || a.Address[0].Source.ChosenShared != (Shared{}) {
		return Value{}, false
	}
	i := slices.IndexFunc(a.Address, func(v Value) bool { return v.Source.ChosenShared != (Shared{}) })
	if i < 0 || a.Address[i].Value == a.Address[0].Value {
		return Value{}, false
	}
	return a.Address[i], true
}
