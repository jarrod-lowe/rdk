package apply

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// countedTries is how many tries of a message its age is counted for. Once a function has had a
// message three times, SQS leaves it out of ApproximateAgeOfOldestMessage:
// https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-available-cloudwatch-metrics.html
const countedTries = 3

// checkAlarms reports each queue whose alarm for a message that waits would go off for one that
// is only tried again: a message that fails twice, and is handled the third time.
func checkAlarms(defs []parse.Definition, given settings.Table, envs []naming.Environment) []diag.Diagnostic {
	types := typesOf(envs)
	var ds []diag.Diagnostic
	for _, q := range defs {
		k, _ := kind.Lookup(q.Kind)
		if q.Kind != "queue" || !kind.AlarmsOf(k, q.Attrs) {
			continue
		}
		f, ok := byName(defs, k.(kind.FunctionCaller).CallsFunctions(q.Attrs)[0].Function)
		if !ok {
			continue // checkCalledFunctions says so
		}
		// The numbers can be the same for some types, which then have one message.
		said := map[string][]string{}
		var found []diag.Diagnostic
		for _, typ := range types {
			d, wrong := tooSoon(q, f, given, typ)
			if !wrong {
				continue
			}
			if said[d.Summary] == nil {
				found = append(found, d)
			}
			said[d.Summary] = append(said[d.Summary], typ)
		}
		for _, d := range found {
			where := said[d.Summary]
			word := "type"
			if len(where) > 1 {
				word = "types"
			}
			d.Summary += fmt.Sprintf(". That is so in environments of the %s %s", word, settings.And(where))
			ds = append(ds, d)
		}
	}
	return ds
}

// typesOf is each type that an environment has, or every one while there are no environments.
func typesOf(envs []naming.Environment) []string {
	if len(envs) == 0 {
		return settings.Types
	}
	return slices.DeleteFunc(slices.Clone(settings.Types), func(typ string) bool {
		return !slices.ContainsFunc(envs, func(e naming.Environment) bool { return e.Type == typ })
	})
}

func byName(defs []parse.Definition, function string) (parse.Definition, bool) {
	i := slices.IndexFunc(defs, func(d parse.Definition) bool { return d.Kind == "lambda" && d.Name == function })
	if i < 0 {
		return parse.Definition{}, false
	}
	return defs[i], true
}

// tooSoon is what is wrong with the alarm of the queue q, whose function is f, in environments
// of one type.
func tooSoon(q, f parse.Definition, given settings.Table, typ string) (diag.Diagnostic, bool) {
	value := func(d parse.Definition, setting string) (any, string) {
		for _, s := range given.All(d.Name) {
			if s.Name == setting {
				v := given.Why(d, s, typ)[0]
				return v.Value, v.Source.Says(DefsDir) + v.Source.ByDefault(DefsDir)
			}
		}
		return nil, ""
	}
	oldest, oldestFrom := value(q, "alarm.oldest_minutes")
	waits, waitsFrom := value(q, "retry.waits_seconds")
	timeout, timeoutFrom := value(f, "timeout_seconds")
	minutes, ok1 := oldest.(int)
	all, ok2 := waits.([]int)
	seconds, ok3 := timeout.(int)
	if !ok1 || !ok2 || !ok3 {
		return diag.Diagnostic{}, false // a policy has no value for the type, which internal/settings says
	}
	counted := all[:min(len(all), countedTries-1)]
	tries := len(counted) + 1
	takes := tries * seconds
	for _, w := range counted {
		takes += w
	}
	if minutes*60 > takes {
		return diag.Diagnostic{}, false
	}
	var parts []string
	switch len(counted) {
	case 0:
	case 1:
		parts = append(parts, fmt.Sprintf("a wait of %d seconds (%s)", counted[0], waitsFrom))
	default:
		parts = append(parts, fmt.Sprintf("waits of %d and %d seconds (%s)", counted[0], counted[1], waitsFrom))
	}
	run := fmt.Sprintf("%d tries of %d seconds each", tries, seconds)
	if tries == 1 {
		run = fmt.Sprintf("one try of %d seconds", seconds)
	}
	parts = append(parts, fmt.Sprintf("%s (the timeout_seconds of %q, %s)", run, f.Name, timeoutFrom))
	return diag.Diagnostic{Code: diag.CodeAlarmTooSoon, File: q.File, Field: schema.PolicyField(kind.InputAlarm),
		Summary: fmt.Sprintf("%q has an alarm for a message that has waited %d minutes (%s), and one that is only tried again can take %d seconds: %s", q.Name, minutes, oldestFrom, takes, strings.Join(parts, ", and ")),
		Hint: fmt.Sprintf("set oldest_minutes to %d or more, under alarms in a policy/queue, and name that entry in the queue with alarm_policy, or as a default of the policy; or lower the waits_seconds, or the function's timeout_seconds",
			takes/60+1)}, true
}
