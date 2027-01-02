package policy

import (
	"regexp"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func aStep(share string, runs int, wait string) map[string]any {
	return map[string]any{StepShare: share, StepTestRuns: runs, StepWait: wait}
}

func aCanary(steps ...map[string]any) map[string]any {
	return map[string]any{RolloutStrategy: StrategyCanary, RolloutSteps: steps}
}

func TestARollout(t *testing.T) {
	type m = map[string]any
	validate := NewRollout().Schema().Validate
	one := func(attrs m) m { return m{RolloutsField: m{"one": attrs}} }
	for name, tt := range map[string]struct {
		attrs       m
		code, field string // what is wrong, or empty
	}{
		"nothing":                 {m{"defaults": m{}}, diag.CodeMissingField, "rollouts"},
		"no rollouts":             {m{"rollouts": m{}}, diag.CodeMissingField, "rollouts"},
		"a default with no value": {m{"defaults": m{"rollout": m{}}}, diag.CodeMissingField, "defaults.rollout"},
		"only a default":          {m{"defaults": m{"rollout": m{"dev": "immediate"}}}, "", ""},
		"all at once":             {one(m{"strategy": "all_at_once"}), "", ""},
		"all at once, with steps": {one(m{"strategy": "all_at_once", "steps": []m{aStep("0%", 1, "0 seconds")}}), diag.CodePolicyEntryUnused, "rollouts.one.steps"},
		"all at once, with alarms": {one(m{"strategy": "all_at_once", "alarms_already_on": "stop"}),
			diag.CodePolicyEntryUnused, "rollouts.one.alarms_already_on"},
		"a canary with no steps":  {one(aCanary()), diag.CodeMissingField, "rollouts.one.steps"},
		"the same share twice":    {one(aCanary(aStep("10%", 1, "1 minute"), aStep("10%", 1, "1 minute"))), "", ""},
		"a share that goes down":  {one(aCanary(aStep("50%", 1, "1 minute"), aStep("10%", 1, "1 minute"))), diag.CodeRolloutShares, "rollouts.one.steps[1].share"},
		"30 minutes":              {one(aCanary(aStep("0%", 20, "30 seconds"), aStep("100%", 10, "2 minutes"))), "", ""},
		"a second more than that": {one(aCanary(aStep("0%", 1, "1 second"), aStep("100%", 15, "2 minutes"))), diag.CodeRolloutTooLong, "rollouts.one.steps"},
	} {
		fe := validate(tt.attrs)
		if fe == nil {
			if tt.code != "" {
				t.Errorf("%s: it passed", name)
			}
			continue
		}
		if fe.Code != tt.code || fe.Field != tt.field || fe.Hint == "" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

// rdk's own rollouts obey the rules for a project's.
func TestRdksRolloutsAreValid(t *testing.T) {
	for name, attrs := range RdkRollouts() {
		if fe := checkRollout(name, attrs); fe != nil {
			t.Errorf("%s: %+v", name, fe)
		}
		plan := PlanOf(attrs)
		if _, real := plan.Waits(); len(plan.Steps) > 1 && real < MinRealWait {
			t.Errorf("%s has %d seconds with real calls", name, real)
		}
	}
	f := RolloutField()
	for _, name := range []any{f.RdkDefault, f.RdkDefaultIn["dev"]} {
		if _, ok := RdkRollouts()[name.(string)]; !ok {
			t.Errorf("the default %v is not one of rdk's", name)
		}
	}
}

func TestTheTextsOfARollout(t *testing.T) {
	share, wait := regexp.MustCompile(sharePattern), regexp.MustCompile(waitPattern)
	for text, ok := range map[string]bool{"0%": true, "7%": true, "10%": true, "99%": true, "100%": true,
		"101%": false, "-1%": false, "10": false, "010%": false, "2.5%": false, "": false, "%": false} {
		if share.MatchString(text) != ok {
			t.Errorf("the share %q: want %v", text, ok)
		}
	}
	for text, want := range map[string]int{"0 seconds": 0, "1 second": 1, "20 seconds": 20, "90 seconds": 90, "1 minute": 60, "2 minutes": 120, "30 minutes": 1800,
		"1 seconds": -1, "2 minute": -1, "20": -1, "20s": -1, "1 hour": -1, "-5 seconds": -1, "1.5 minutes": -1, "": -1} {
		if wait.MatchString(text) != (want >= 0) {
			t.Errorf("the wait %q: want %d", text, want)
		}
		if want >= 0 && waitSeconds(text) != want {
			t.Errorf("%q is %d seconds, want %d", text, waitSeconds(text), want)
		}
	}
	for seconds, want := range map[int]string{0: "0 seconds", 1: "1 second", 60: "1 minute", 100: "1 minute and 40 seconds", 1800: "30 minutes", 121: "2 minutes and 1 second"} {
		if got := Duration(seconds); got != want {
			t.Errorf("%d: %q", seconds, got)
		}
	}
}
