package settings

import (
	"fmt"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// rollout is one that a policy defines (DD-86). The policy is empty for one of rdk's own.
type rollout struct {
	policy parse.Definition
	plan   policy.RolloutPlan
}

// Rollout is how new code of the project's functions gets its share of the calls in environments of one type.
type Rollout struct {
	Name string
	policy.RolloutPlan
	// DefinedIn is the policy with the rollout, and is empty for one of rdk's own.
	DefinedIn Source
	// Source is the default that names it, and is empty for rdk's own.
	Source Source
}

// Rollout is the one that the functions have in environments of one type.
func (t Table) Rollout(typ string) Rollout { return t.rules.rolloutsIn(typ)[0] }

// rolloutsIn is every rollout that a default names for environments of one type, and then rdk's own. The first holds.
func (r rules) rolloutsIn(typ string) []Rollout {
	field := policy.RolloutField()
	var out []Rollout
	for _, v := range append(r.defaultsOf([]string{policy.Rollout}, field.EntryBlock(), typ), Value{Value: rdks(field, typ)}) {
		name, _ := v.Value.(string)
		is, _ := r.rollout(name) // checkRollouts has refused a name that there is not
		one := Rollout{Name: name, RolloutPlan: is.plan, Source: v.Source}
		if is.policy.File != "" {
			one.DefinedIn = Source{File: is.policy.File, Shared: SharedOf(is.policy), Field: field.EntryBlock(), Entry: name}
		}
		out = append(out, one)
	}
	return out
}

// rollout is the one with a name: a policy's, or else rdk's own.
func (r rules) rollout(name string) (rollout, bool) {
	if one, ok := r.rollouts[name]; ok {
		return one, true
	}
	attrs, ok := policy.RdkRollouts()[name]
	return rollout{plan: policy.PlanOf(attrs)}, ok
}

// The rows that rdk explain and the audit report have for each function: which rollout it is, and what that means.
const (
	rolloutRow  = "rollout"
	rolloutWith = rolloutRow + "." + policy.RolloutStrategy
	rolloutIn   = rolloutRow + "." + policy.RolloutSteps
)

// rolloutItems is those rows as settings of a function. Only the pipeline has a use for them.
func rolloutItems() []item {
	field := policy.RolloutField()
	rdkOwn := func(of func(policy.RolloutPlan) any) (any, map[string]any) {
		plan := func(name any) any { return of(policy.PlanOf(policy.RdkRollouts()[fmt.Sprint(name)])) }
		in := map[string]any{}
		for typ, name := range field.RdkDefaultIn {
			in[typ] = plan(name)
		}
		return plan(field.RdkDefault), in
	}
	strategy := policy.StrategyField()
	strategy.RdkDefault, strategy.RdkDefaultIn = rdkOwn(func(p policy.RolloutPlan) any { return p.Strategy })
	steps := schema.Field{Name: policy.RolloutSteps, Type: schema.StringType, LessSafe: schema.LessSafeIf(policy.RolloutNoCalls, policy.NoCallsShares()...),
		Description: "The share of the calls in each step of the rollout."}
	steps.RdkDefault, steps.RdkDefaultIn = rdkOwn(func(p policy.RolloutPlan) any { return p.Shares() })
	name := field
	name.Name, name.Entry, name.LessSafe = rolloutRow, nil, schema.NoneLessSafe // the strategy and the steps say what is less safe
	return []item{
		{path: []string{rolloutRow}, field: name, from: policy.Rollout, forPipeline: true},
		{path: []string{rolloutRow, policy.RolloutStrategy}, field: strategy, from: policy.Rollout, forPipeline: true},
		{path: []string{rolloutRow, policy.RolloutSteps}, field: steps, from: policy.Rollout, forPipeline: true},
	}
}

// rolloutSays is rules.says for one of those rows.
func (r rules) rolloutSays(i item, typ string) []Value {
	var out []Value
	for _, one := range r.rolloutsIn(typ) {
		v := Value{Source: one.Source}
		if one.DefinedIn.File != "" && i.name() != rolloutRow {
			v.Source = one.DefinedIn
			v.Source.Chosen, v.Source.ChosenShared = one.Source.File, one.Source.Shared
		}
		switch i.name() {
		case rolloutRow:
			v.Value = one.Name
		case rolloutWith:
			v.Value = one.Strategy
		case rolloutIn:
			if one.Strategy != policy.StrategyCanary {
				if len(out) == 0 {
					return []Value{{Source: Source{Unused: rolloutWith + " is " + one.Strategy}}}
				}
				continue
			}
			v.Value = one.Shares()
		}
		out = append(out, v)
	}
	return out
}

// readRollouts collects the rollouts of every policy. Two cannot have one name, but one can have that of one of rdk's.
func readRollouts(policies []parse.Definition) (map[string]rollout, []diag.Diagnostic) {
	out := map[string]rollout{}
	var ds []diag.Diagnostic
	for _, d := range policies {
		if d.Kind != policy.Rollout {
			continue
		}
		byName, _ := d.Attrs[policy.RolloutsField].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(byName)) {
			if first, ok := out[name]; ok {
				ds = append(ds, Twice(diag.CodePolicyEntryDuplicate, fmt.Sprintf("the rollout %q", name), policy.RolloutsField+"."+name, d, first.policy))
				continue
			}
			attrs, _ := byName[name].(map[string]any)
			out[name] = rollout{policy: d, plan: policy.PlanOf(attrs)}
		}
	}
	return out, ds
}

// checkRollouts checks that there is each rollout that a default names.
func (r rules) checkRollouts(policies []parse.Definition) []diag.Diagnostic {
	known := slices.Collect(maps.Keys(policy.RdkRollouts()))
	known = slices.AppendSeq(known, maps.Keys(r.rollouts))
	slices.Sort(known)
	known = slices.Compact(known)
	var ds []diag.Diagnostic
	for _, d := range policies {
		if d.Kind != policy.Rollout {
			continue
		}
		values, _ := defaultsIn(d)[rolloutRow].(map[string]any)
		for _, key := range slices.Sorted(maps.Keys(values)) {
			name, _ := values[key].(string)
			if _, ok := r.rollout(name); ok {
				continue
			}
			hint := "the rollouts are " + And(known) + ". Or define it under " + policy.RolloutsField + ", in this policy or in another"
			if d.From != (parse.Source{}) {
				hint += " of the same source"
			}
			field := "defaults." + rolloutRow + "." + key
			ds = append(ds, diag.Diagnostic{Code: diag.CodePolicyEntryUnknown, File: d.File, Field: field,
				Summary: fmt.Sprintf("%q is %q, which neither a policy nor rdk defines", field, name), Hint: hint})
		}
	}
	return ds
}

// shortRollouts warns of each rollout that some environment has, and that gives alarms too little time to see a fault.
// One with no real calls is not for alarms to judge.
func (r rules) shortRollouts(defs []parse.Definition, envs []naming.Environment) []diag.Diagnostic {
	if !slices.ContainsFunc(defs, func(d parse.Definition) bool { return d.Kind == lambda.Name }) {
		return nil
	}
	if len(envs) == 0 {
		envs = everyType()
	}
	var ds []diag.Diagnostic
	said := map[string]bool{}
	for _, e := range envs {
		one := r.rolloutsIn(e.Type)[0]
		_, real := one.Waits()
		shares := slices.ContainsFunc(one.Steps, func(s policy.RolloutStep) bool { return s.Share > 0 })
		if !shares || real >= policy.MinRealWait || said[one.Name] {
			continue
		}
		said[one.Name] = true
		ds = append(ds, diag.Diagnostic{Code: diag.CodeRolloutTooShort, File: one.DefinedIn.File, Field: policy.RolloutsField + "." + one.Name,
			Summary: fmt.Sprintf("the steps of the rollout %q that have real calls wait for %s together, and an alarm can take 1.5 to 4.5 minutes to come, so it may be over before one does", one.Name, policy.Duration(real)),
			Hint:    fmt.Sprintf("have them add up to %s or more: raise %s or %s of a step with a %s above 0%%", policy.Duration(policy.MinRealWait), policy.StepTestRuns, policy.StepWait, policy.StepShare)})
	}
	return ds
}
