// Package schedule is the schedule resource kind: it starts functions and jobs, and sends messages to queues, at the
// times that its definition says, with Amazon EventBridge Scheduler (DD-70).
package schedule

import (
	"embed"
	"fmt"
	"io/fs"

	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Name is the kind's name as written in a definition file's `kind:` field.
const Name = "schedule"

const (
	enabledField = "enabled"

	// The defaults are also in the module's variables.tf. A test compares the two.
	defaultEnabled = true
	defaultErrors  = 1
)

// Kind is the schedule resource kind.
type Kind struct {
	module fs.FS
}

// New returns the schedule kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Policies lists the kinds of policy that a schedule accepts.
func (Kind) Policies() []string { return []string{"policy/" + Name} }

func intp(n int) *int { return &n }

// Schema returns the kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "Starts something at the times that you say, with Amazon EventBridge Scheduler. It connects to queues, to which it sends a message, and to functions and step functions, which it starts. " +
			"Each connection is started separately. A start can be up to a minute late, and in rare cases one comes twice.",
		Validate: checkWhen,
		Data:     schema.HandlesNoData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the names in AWS from it. The method of a function that it starts has it too: DailySweep for daily-sweep.",
				Example:     "daily-sweep"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this schedule is for. It is also the Purpose tag, where a character that AWS does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Finds anything that was missed"},
			{Name: timeField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Pattern: `^([01][0-9]|2[0-3]):[0-5][0-9]$`, PatternHint: "a time of the day as HH:MM, from 00:00 to 23:59",
				Description: "The time of the day when it runs, as HH:MM. A schedule has this or every. A time that the clocks of the place skip when summer time starts is refused, as AWS would not run it that day. One that comes twice when summer time ends runs once.",
				Example:     `"03:30"`},
			{Name: zoneField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Needs: timeField,
				Description: "Where it is that time: a name of a place in the IANA time zone database, or UTC. Needed with time. An offset such as +13:00 is refused, as it has no summer time.",
				Example:     oneZone},
			{Name: daysField, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Unique: true, NotEmpty: true, Needs: timeField,
				Description: "The days of the week on which it runs. The default is every day. Not with days_of_month.",
				Example:     "[monday, thursday]",
				Item: &schema.Field{Type: schema.StringType, Choices: append(append([]string{}, weekDays[1:]...), weekDays[0]),
					Description: "A day of the week.", Example: "monday"}},
			{Name: daysOfMonthField, Type: schema.ListType, LessSafe: schema.NoneLessSafe, NotEmpty: true, Needs: timeField,
				Description: "The days of the month on which it runs: numbers from 1 to 28, or [last] for the last day, whatever its number. Not with days.",
				Example:     "[1, 15]",
				Item: &schema.Field{Type: schema.IntType, Min: intp(1), Max: intp(28), Words: []string{lastDay},
					Description: "A day of the month, which every month has.", Example: "1"}},
			{Name: everyField, Type: schema.StringType, LessSafe: schema.NoneLessSafe,
				Description: "How often it runs, all day long: a number of minutes that divides an hour, or of hours that divides a day. It counts from midnight UTC, and changes of the clocks make no difference. A schedule has this or time.",
				Example:     "15 minutes"},
			{Name: enabledField, Type: schema.BoolType, LessSafe: schema.NoneLessSafe, ByType: true, OwnDefault: defaultEnabled,
				Description: "Whether it runs: one value, or a value for each type of environment. Default true. With false everything is still in AWS, and nothing is started. A schedule that you switch off by hand in AWS is on again after the next deployment.",
				Example:     "{ default: true, dev: false }"},
			alarm.PolicyField("a schedule", fmt.Sprintf("%d start that AWS could not make", defaultErrors),
				alarm.Count("errors", defaultErrors, "failures of AWS to start something, in 5 minutes")),
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. ConnectionInputs adds the queues.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	cron, zone := expression(attrs)
	functions, texts := map[string]any{}, map[string]any{}
	name, _ := attrs["name"].(string)
	for _, t := range targetsOf(attrs) {
		if t.message == nil {
			functions[t.name] = "${module." + t.name + ".function_arn}"
		}
		text, err := t.input(name)
		if err != nil {
			return nil, fmt.Errorf("schedule: internal error: the input for %q (parse should have rejected it): %w", t.name, err)
		}
		texts[t.name] = asText.Replace(text)
	}
	out := map[string]any{"description": attrs["description"], "expression": cron, zoneField: zone, "function_arns": functions, "inputs": texts}
	switch enabled := attrs[enabledField].(type) {
	case nil:
	case schema.ByType:
		return nil, fmt.Errorf("schedule: internal error: %s still has a value for each type of environment", enabledField)
	default:
		out[enabledField] = enabled
	}
	return out, nil
}

const (
	inputRoleName  = "role_name"
	inputAlarmName = "errors_alarm_name"
	inputSchedules = "schedule_names"

	// maxName is AWS's limit for a group and for a schedule, and IAM's for a role:
	// https://docs.aws.amazon.com/scheduler/latest/APIReference/API_CreateSchedule.html
	maxName = 64
)

// NameInputs lists the inputs NameNeeds fills, but for those of the schedules.
func (Kind) NameInputs() []string { return []string{"name", inputAlarmName, inputRoleName} }

// EntryNamesInput and EntryNames give the module a name for each schedule in AWS, by the name of what it
// starts.
func (Kind) EntryNamesInput() string { return inputSchedules }

// EntryNames is described with EntryNamesInput.
func (Kind) EntryNames(attrs map[string]any) []string {
	var out []string
	for _, t := range targetsOf(attrs) {
		out = append(out, t.name)
	}
	return out
}

// NameNeeds is the names of the group, the role, the alarm and each schedule. AWS wants a schedule's name to
// be the only one in its group, and each definition has a group.
func (k Kind) NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	name, _ := attrs["name"].(string)
	groups, err := naming.AWS("scheduler-group", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	roles, err := naming.AWS("iam-role", env.Account)
	if err != nil {
		return nil, err
	}
	schedules, err := naming.AWS("scheduler-schedule", env.Account, env.Region, name)
	if err != nil {
		return nil, err
	}
	errors, err := alarm.Need(env, inputAlarmName, "alarm for failed starts", "errors")
	if err != nil {
		return nil, err
	}
	shape := naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxName}
	out := []naming.Need{
		{Input: "name", Label: "schedule group", Namespace: groups, Shape: shape},
		{Input: inputRoleName, Label: "scheduler role", Namespace: roles, Shape: shape},
		errors,
	}
	for _, target := range k.EntryNames(attrs) {
		out = append(out, naming.Need{Input: naming.EntryInput(inputSchedules, target), Label: "schedule for " + target, Namespace: schedules, Shape: shape, Qualifier: target,
			LengthHint: fmt.Sprintf("so does a shorter one for %q, which is in this name too", target)})
	}
	return out, nil
}

// CreatesRoles marks the module as one with a role: the one with which AWS starts things.
func (Kind) CreatesRoles() {}

// MakesAlarms is always so.
func (Kind) MakesAlarms(map[string]any) bool { return true }

// ShownOnDashboard marks the module as one that says what the dashboard shows of a schedule.
func (Kind) ShownOnDashboard() {}
