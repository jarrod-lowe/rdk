package policy

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Rollout is the kind of policy that says how new code gets its share of the calls (DD-86). It is about
// every function of the project, and no definition names a rollout: a default does, for each type of
// environment. The pipeline does what it says (canary.sh).
const Rollout = Prefix + "rollout"

// RolloutsField is the block of a policy that has the rollouts.
const RolloutsField = "rollouts"

// The settings of a rollout, and of one of its steps.
const (
	RolloutStrategy  = "strategy"
	RolloutSteps     = "steps"
	RolloutAlarmsOn  = "alarms_already_on"
	StepShare        = "share"
	StepTestRuns     = "test_runs"
	StepWait         = "wait_after_each"
	StrategyCanary   = "canary"      // step by step
	StrategyAtOnce   = "all_at_once" // every call as soon as it is deployed
	AlarmsOnIgnore   = "ignore"
	AlarmsOnStop     = "stop"
	rolloutEntryName = "rollout"
)

// RolloutAtOnce is what the audit report calls a rollout that gives new code every call at once, which rdk's own do
// in no environment (DD-88).
const RolloutAtOnce = "rollout-all-at-once"

// RolloutNoCalls is what it calls a canary that gives new code no share of the real calls before all of them, where
// rdk's own rollout gives it one.
const RolloutNoCalls = "rollout-without-real-calls"

// The limits of a rollout. Each is in the policy's documentation too.
const (
	// MaxRolloutWait is the most that the waits can add up to, in seconds.
	MaxRolloutWait = 30 * 60
	// MinRealWait is how long the steps with real calls should be, in seconds: an alarm came 1.5 to 4.5 minutes after
	// a failure (measured), so a shorter rollout is over before it.
	MinRealWait = 5 * 60
)

// RolloutPlan is one rollout, with its texts read.
type RolloutPlan struct {
	Strategy        string
	Steps           []RolloutStep
	AlarmsAlreadyOn string // empty for StrategyAtOnce
}

// RolloutStep is one step of a RolloutPlan.
type RolloutStep struct {
	Share       int // of the calls, in percent
	TestRuns    int
	WaitSeconds int // after each test run
}

// Waits is how long all the waits are together, in seconds, and how long those with real calls are.
func (p RolloutPlan) Waits() (all, real int) {
	for _, s := range p.Steps {
		n := s.TestRuns * s.WaitSeconds
		all += n
		if s.Share > 0 {
			real += n
		}
	}
	return all, real
}

// Shares is the share of each step in words, such as "0%, 10%, 50%".
func (p RolloutPlan) Shares() string {
	var out []string
	for _, s := range p.Steps {
		out = append(out, fmt.Sprintf("%d%%", s.Share))
	}
	return strings.Join(out, ", ")
}

// RdkRollouts is the rollouts of the default policy, as a policy's file would have them. A project can name each,
// and can define its own with the same name.
func RdkRollouts() map[string]map[string]any {
	step := func(share string, runs int, wait string) map[string]any {
		return map[string]any{StepShare: share, StepTestRuns: runs, StepWait: wait}
	}
	return map[string]map[string]any{
		"careful": {RolloutStrategy: StrategyCanary, RolloutAlarmsOn: AlarmsOnIgnore, RolloutSteps: []map[string]any{
			step("0%", 2, "20 seconds"), step("10%", 5, "1 minute"), step("50%", 5, "1 minute")}},
		"quick": {RolloutStrategy: StrategyCanary, RolloutAlarmsOn: AlarmsOnIgnore, RolloutSteps: []map[string]any{
			step("0%", 1, "0 seconds")}},
		"immediate": {RolloutStrategy: StrategyAtOnce},
	}
}

// Shares and waits as a policy writes them. TestTheTextsOfARollout has what each takes.
const (
	sharePattern = `^(100|[1-9]?[0-9])%$`
	waitPattern  = `^(1 (second|minute)|(0|[2-9]|[1-9][0-9]{1,3}) seconds|([2-9]|[1-9][0-9]) minutes)$`
)

// RolloutField is which rollout an environment has, as a field that would name an entry of this policy. No definition
// has it: only a default of the policy names a rollout.
func RolloutField() schema.Field {
	return schema.Field{Name: schema.PolicyField(rolloutEntryName), Type: schema.IdentifierType, EntriesIn: RolloutsField, Example: "careful",
		RdkDefault: "careful", RdkDefaultIn: map[string]any{naming.TypeDev: "quick"},
		Description: "The name of a rollout: one under " + RolloutsField + " in a policy of this kind, or careful, quick or immediate, which rdk has.",
		Entry:       rolloutSettings()}
}

// StrategyField is how new code takes over.
func StrategyField() schema.Field {
	return schema.Field{Name: RolloutStrategy, Type: schema.StringType, Required: true, Choices: []string{StrategyCanary, StrategyAtOnce}, Example: StrategyCanary,
		LessSafe:    schema.LessSafeIf(RolloutAtOnce, StrategyAtOnce),
		Description: "How new code takes over. With canary the pipeline moves the calls to it step by step, and back if something goes wrong. With all_at_once it gets every call as soon as it is deployed: nothing is tested or watched first, and nothing goes back by itself. The other settings are for canary only."}
}

// maxSteps is the most steps that a rollout can have.
const maxSteps = 20

// NoCallsShares is every text that RolloutPlan.Shares has for a rollout whose steps all have a share of 0%.
func NoCallsShares() []any {
	var out []any
	for n := range maxSteps {
		out = append(out, RolloutPlan{Steps: make([]RolloutStep, n+1)}.Shares())
	}
	return out
}

func rolloutSettings() []schema.Field {
	return []schema.Field{
		StrategyField(),
		{Name: RolloutSteps, Type: schema.ListType, NotEmpty: true, MaxItems: maxSteps,
			Description: "What a canary does, in order. After the last step the new version gets every call. All the waits together can be 30 minutes at most.",
			Example:     `[{ share: 0%, test_runs: 2, wait_after_each: 20 seconds }, { share: 10%, test_runs: 5, wait_after_each: 1 minute }]`,
			Item: &schema.Field{Type: schema.ObjectType, Description: "One step.", Example: "{ share: 10%, test_runs: 5, wait_after_each: 1 minute }",
				Fields: []schema.Field{
					{Name: StepShare, Type: schema.StringType, Required: true, LessSafe: schema.NoneLessSafe, Example: "10%",
						Pattern: sharePattern, PatternHint: "a whole percentage from 0% to 100%, such as 10%",
						Description: "How much of the calls the new version gets in this step, from 0% to 100%. It cannot go down from one step to the next."},
					{Name: StepTestRuns, Type: schema.IntType, Required: true, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(MaxRolloutWait), Example: "5",
						Description: "How many times the step runs the tests and then waits, at least 1."},
					{Name: StepWait, Type: schema.StringType, Required: true, LessSafe: schema.NoneLessSafe, Example: "1 minute",
						Pattern: waitPattern, PatternHint: "a number of seconds or minutes, such as 20 seconds, 1 minute or 2 minutes",
						Description: "How long it waits after each test run, before it looks at the alarms."},
				}}},
		{Name: RolloutAlarmsOn, Type: schema.StringType, Choices: []string{AlarmsOnIgnore, AlarmsOnStop}, OwnDefault: AlarmsOnIgnore, LessSafe: schema.NoneLessSafe, Example: AlarmsOnStop,
			Description: "What a canary does about an alarm that was on before it began. ignore passes over it with a warning, until it has been off. stop leaves the old code in place and fails the deployment. The default is ignore."},
	}
}

// RolloutKind is policy/rollout.
type RolloutKind struct{}

// NewRollout returns the kind policy/rollout.
func NewRollout() RolloutKind { return RolloutKind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (RolloutKind) Name() string { return Rollout }

// RolloutExample is a block of rollouts to copy, for a hint.
const RolloutExample = "rollouts:\n  slow:\n    strategy: canary\n    steps:\n      - { share: 0%, test_runs: 2, wait_after_each: 20 seconds }\n      - { share: 10%, test_runs: 10, wait_after_each: 1 minute }"

// Schema returns the field metadata.
func (RolloutKind) Schema() schema.Kind {
	field := RolloutField()
	defaults, _ := byType([]schema.Field{field}, false, func(schema.Field) bool { return true })
	const example = "{ strategy: canary, steps: [{ share: 10%, test_runs: 5, wait_after_each: 1 minute }] }"
	return schema.Kind{
		Name: Rollout,
		Description: "How new code of the project's functions gets its share of the calls: step by step, with a way back, or all at once. It is the same for every function, and is for each type of environment. " +
			"Without such a policy an environment of the type dev has the rollout quick, and any other has careful.",
		Data:     schema.HandlesNoData,
		Validate: validateRollout,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "rollout"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     "How new code gets its share of the calls"},
			{Name: RolloutsField, Type: schema.MapType,
				Description: "The rollouts that a default can name, by the names that you choose. rdk has careful, quick and immediate. One of yours with such a name takes the place of rdk's.",
				Example:     "{ slow: " + example + " }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: rolloutSettings(),
					Description: "One rollout.", Example: example}},
			{Name: "defaults", Type: schema.ObjectType, Fields: defaults,
				Description: "Which rollout the functions have. A type of environment with no value has rdk's own: quick for dev, and careful for the others.",
				Example:     "{ rollout: { default: careful, dev: immediate } }"},
		},
	}
}

// validateRollout refuses a policy that says nothing, and a rollout that cannot be.
func validateRollout(attrs map[string]any) *schema.FieldError {
	rollouts, given := attrs[RolloutsField].(map[string]any)
	if given && len(rollouts) == 0 {
		return &schema.FieldError{Code: diag.CodeMissingField, Field: RolloutsField,
			Summary: fmt.Sprintf("%q has no value, so it says nothing", RolloutsField), Hint: "add a rollout, for example:\n" + RolloutExample}
	}
	for _, name := range slices.Sorted(maps.Keys(rollouts)) {
		one, _ := rollouts[name].(map[string]any)
		if fe := checkRollout(RolloutsField+"."+name, one); fe != nil {
			return fe
		}
	}
	defaults, _ := attrs["defaults"].(map[string]any) // parse adds an empty one
	values, named := defaults[rolloutEntryName].(map[string]any)
	if named && len(values) == 0 {
		return noValue("defaults." + rolloutEntryName)
	}
	if !given && !named {
		return &schema.FieldError{Code: diag.CodeMissingField, Field: RolloutsField,
			Summary: "the policy has no " + RolloutsField + " and no defaults, so it says nothing",
			Hint:    "add one, for example defaults: { rollout: { default: careful, dev: immediate } }"}
	}
	return nil
}

func checkRollout(at string, attrs map[string]any) *schema.FieldError {
	steps, _ := attrs[RolloutSteps].([]map[string]any)
	if attrs[RolloutStrategy] == StrategyAtOnce {
		for _, other := range []string{RolloutSteps, RolloutAlarmsOn} {
			if _, ok := attrs[other]; ok {
				return &schema.FieldError{Code: diag.CodePolicyEntryUnused, Field: at + "." + other,
					Summary: fmt.Sprintf("%q does nothing: it is only for where %s is %s, and it is %s here", at+"."+other, RolloutStrategy, StrategyCanary, StrategyAtOnce),
					Hint:    fmt.Sprintf("remove it, or set %s to %s", RolloutStrategy, StrategyCanary)}
			}
		}
		return nil
	}
	if len(steps) == 0 {
		return &schema.FieldError{Code: diag.CodeMissingField, Field: at + "." + RolloutSteps,
			Summary: fmt.Sprintf("%q has no %s, and a canary needs them", at, RolloutSteps),
			Hint:    "add them, for example:\n" + RolloutExample}
	}
	plan := PlanOf(attrs)
	for i, s := range plan.Steps {
		if i > 0 && s.Share < plan.Steps[i-1].Share {
			field := fmt.Sprintf("%s.%s[%d].%s", at, RolloutSteps, i, StepShare)
			return &schema.FieldError{Code: diag.CodeRolloutShares, Field: field,
				Summary: fmt.Sprintf("%q is %d%%, and the step before has %d%%: the share of the new version cannot go down", field, s.Share, plan.Steps[i-1].Share),
				Hint:    "put the steps in the order of their shares. If something goes wrong, the pipeline goes back by itself"}
		}
	}
	if all, _ := plan.Waits(); all > MaxRolloutWait {
		return &schema.FieldError{Code: diag.CodeRolloutTooLong, Field: at + "." + RolloutSteps,
			Summary: fmt.Sprintf("the waits of %q add up to %s, and %s is the most", at, Duration(all), Duration(MaxRolloutWait)),
			Hint:    "lower " + StepTestRuns + " or " + StepWait + " in some steps, or leave a step out"}
	}
	return nil
}

// PlanOf reads the settings of a rollout that parse has checked, or one of RdkRollouts.
func PlanOf(attrs map[string]any) RolloutPlan {
	out := RolloutPlan{}
	out.Strategy, _ = attrs[RolloutStrategy].(string)
	if out.Strategy != StrategyCanary {
		return out
	}
	if out.AlarmsAlreadyOn, _ = attrs[RolloutAlarmsOn].(string); out.AlarmsAlreadyOn == "" {
		out.AlarmsAlreadyOn = AlarmsOnIgnore
	}
	steps, _ := attrs[RolloutSteps].([]map[string]any)
	for _, s := range steps {
		share, _ := s[StepShare].(string)
		wait, _ := s[StepWait].(string)
		step := RolloutStep{WaitSeconds: waitSeconds(wait)}
		step.Share, _ = strconv.Atoi(strings.TrimSuffix(share, "%"))
		step.TestRuns, _ = s[StepTestRuns].(int)
		out.Steps = append(out.Steps, step)
	}
	return out
}

func waitSeconds(text string) int {
	number, unit, _ := strings.Cut(text, " ")
	n, _ := strconv.Atoi(number)
	if strings.HasPrefix(unit, "minute") {
		return n * 60
	}
	return n
}

// Duration is a number of seconds in words: 40 seconds, 1 minute, 10 minutes and 40 seconds.
func Duration(seconds int) string {
	count := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	minutes, rest := seconds/60, seconds%60
	switch {
	case minutes == 0:
		return count(rest, "second")
	case rest == 0:
		return count(minutes, "minute")
	}
	return count(minutes, "minute") + " and " + count(rest, "second")
}
