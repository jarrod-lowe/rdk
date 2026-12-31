package apply

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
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
// is only delayed and tried again: a message that fails twice, and is handled the third time.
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
			continue // the resolver says so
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

// checkAlarmTopics reports each environment whose alarms send messages, and that has no topic to
// send them to (DD-58). rdk makes none, so nobody would be told, and nothing would say so.
func checkAlarmTopics(defs []parse.Definition, given settings.Table, deps []deployment.Deployment) []diag.Diagnostic {
	// Whether alarms send is one answer for the whole project, so any definition with alarms will do.
	var with string
	var send settings.Setting
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if !kind.AlarmsOf(k, d.Attrs) || with != "" && d.Name > with {
			continue
		}
		for _, s := range given.All(d.Name) {
			if slices.Equal(s.Path, []string{kind.InputAlarm, kind.AlarmSend}) {
				with, send = d.Name, s
			}
		}
	}
	types := map[string]string{}
	for _, d := range defs {
		if d.Kind == "environment" {
			types[d.Name] = environment.FromAttrs(d.Attrs).Type
		}
	}
	var ds []diag.Diagnostic
	for _, dep := range deps {
		for _, name := range slices.Sorted(maps.Keys(dep.Environments)) {
			e := dep.Environments[name]
			if sends, _ := send.In[name].Value.(bool); !sends || e.AlarmTopic != "" {
				continue
			}
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodeDeploymentAlarmTopicMissing,
				File:    e.File,
				Field:   "environments." + name + ".alarm_topic",
				Summary: fmt.Sprintf("the environment %q has alarms, such as those of %q, and no alarm_topic, so nobody would get them", name, with),
				Hint: fmt.Sprintf("add alarm_topic, the ARN of an SNS topic in %s, to environments.%s in this deployment file (\"Get the alarms\" in rdk's README says how to make one); or, if nobody is to get them, have a kind: policy/alarms with send: { default: true, %s: false }, which holds for every environment of the type %s",
					e.Region, name, types[name], types[name]),
			})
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
	wait, delayFrom := value(q, "delay.delay_seconds")
	minutes, ok1 := oldest.(int)
	all, ok2 := waits.([]int)
	seconds, ok3 := timeout.(int)
	delay, ok4 := wait.(int)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return diag.Diagnostic{}, false // a policy has no value for the type, which internal/settings says
	}
	counted := all[:min(len(all), countedTries-1)]
	tries := len(counted) + 1
	takes := delay + tries*seconds
	for _, w := range counted {
		takes += w
	}
	if minutes*60 > takes {
		return diag.Diagnostic{}, false
	}
	var parts []string
	lower := "the waits_seconds, or"
	if delay > 0 {
		parts = append(parts, fmt.Sprintf("a delay of %d seconds (%s)", delay, delayFrom))
		lower = "the delay_seconds, the waits_seconds, or"
	}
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
	return diag.Diagnostic{Code: diag.CodeAlarmTooSoon, File: q.File, Field: lambda.SettingField(f.Name, schema.PolicyField(kind.InputAlarm)),
		Summary: fmt.Sprintf("%q has an alarm for a message that has waited %d minutes (%s), and one that is only tried again can take %d seconds: %s", q.Name, minutes, oldestFrom, takes, strings.Join(parts, ", and ")),
		Hint: fmt.Sprintf("set oldest_minutes to %d or more, under alarms in a policy/queue, and name that entry with alarm_policy in the queue's connection to the function, or as a default of the policy; or lower %s the function's timeout_seconds",
			takes/60+1, lower)}, true
}
