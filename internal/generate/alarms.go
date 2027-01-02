package generate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// alarmsText is what the README says of alarms, whatever the project has.
const alarmsText = `
## Alarms

rdk makes these by itself, in every environment:

- A queue with a function has one for messages that were set aside (` + "`alarm.set_aside`" + ` is how many), one
  for a message that waits too long (` + "`alarm.oldest_minutes`" + `), and one for a queue that is stopped, which has
  no limit to set: it goes off when nothing has asked for messages for 10 minutes, or for 5 minutes more than the
  function's timeout if that is longer.
- A function has one for runs that crash, run out of time or return an error to AWS
  (` + "`alarm.errors`" + ` is how many in 5 minutes). An error of your code behind an API or a queue is none of
  those: the API's alarm, or the queue's, is about that.
- An API has one for its answers in the 500s (` + "`alarm.errors`" + ` is how many in 5 minutes). Calls to its second
  address, for new code, do not count.
- A schedule has one for starts that AWS could not make (` + "`alarm.errors`" + ` is how many in 5 minutes). What a
  function, a queue or a step function then does with the run has the alarm of that.
- A step function has one for jobs that failed or ran out of time (` + "`alarm.failed`" + ` is how many in 5 minutes).
  A step that goes well at a later try is not one, and neither is a job that someone stops.
- Tests that run all the time have one for runs that fail (` + "`alarm.failures_in_a_row`" + ` is how many, one after another).
  If it says INSUFFICIENT_DATA, the tests do not run at all. That is a message too.
- A CDN has one for its answers in the 500s (` + "`alarm.errors`" + ` is how many within 5 minutes). AWS has the numbers
  of CDNs in one Region only, some minutes late. So a function of rdk's own reads them, once a minute for each CDN,
  and the alarm goes on for about 15 minutes after the last such answer. If it says INSUFFICIENT_DATA, that
  function does not answer, and nothing watches the CDN: its log says why. That is a message too. A site that nobody
  can reach sets nothing off, as it has no visits.
- A table that sends events has four: for events that no bus took (` + "`alarm.unsent`" + `), for those that wait
  (` + "`alarm.waiting_minutes`" + `), for a relay that is behind (` + "`alarm.behind_minutes`" + `) and for one that crashes
  (` + "`alarm.relay_errors`" + `).
- A queue that gets events from a bus has two: for records of events that did not reach it (` + "`alarm.undelivered`" + `), and for
  events in 5 minutes that AWS could not leave a record of (` + "`alarm.unrecorded`" + `).

An alarm sends one message when it goes off, and one when it is over, and nothing in between. So it
says nothing new of a second message that is set aside, until that queue is empty again. When an alarm is
new it also sends one that says OK. The text of an alarm says what is wrong and where to look, and has names and numbers only.

They go to an SNS topic of your own: the ` + "`alarm_topic`" + ` of the environment in the deployment file. rdk makes
none, and "Who gets the alarms" in the ` + "`README.md`" + ` of each account, in ` + "`bootstrap/`" + `, has the commands to make
one. To get the messages by email, with the ARN of the topic:

` + "```sh" + `
aws sns subscribe --region <region> --topic-arn <topic> --protocol email --notification-endpoint <address>
` + "```" + `

AWS sends a link to that address. Do not follow it. Copy the text after ` + "`Token=`" + ` in it, up to the next
` + "`&`" + `, and confirm with this, so that nobody who is sent one of the messages can end your subscription:

` + "```sh" + `
aws sns confirm-subscription --region <region> --topic-arn <topic> --token <token> --authenticate-on-unsubscribe true
` + "```" + `

`

// placesText says where a policy sends the alarms of each environment (DD-85). It is empty if none does. What a
// deployment file says instead is not here, as the README is the same for every deployment.
func placesText(envs []naming.Environment, given settings.Table) string {
	var lines string
	for _, e := range envs {
		places := given.AlarmPlaces(e.Type)
		if len(places) == 0 || !given.AlarmsSend(e.Type) {
			continue
		}
		p := places[0]
		account := "the environment's own account"
		if p.Account != "" {
			account = "the account " + codeSpan(p.Account)
		}
		lines += fmt.Sprintf("- %s: the topic %s in %s (%s)\n", codeSpan(e.Name), codeSpan(p.Topic), account, entryText(p.Source))
	}
	if lines == "" {
		return ""
	}
	return "\nWhere they go, by policy. An " + "`alarm_topic`" + " in the deployment file comes before this, and " + "`rdk explain`" + " then shows both:\n\n" + lines
}

// alarmsSection says which alarms there are, when they go off, and how to get what they send. It
// is empty for a project that has none.
func alarmsSection(defs []parse.Definition, envs []naming.Environment, given settings.Table) string {
	if len(envs) == 0 {
		return ""
	}
	defs = slices.Clone(defs)
	slices.SortFunc(defs, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	var limits, send string
	for _, d := range defs {
		if k, _ := kind.Lookup(d.Kind); !kind.AlarmsOf(k, d.Attrs) {
			continue
		}
		for _, s := range given.All(d.Name) {
			switch {
			case s.Path[0] != kind.InputAlarm:
			case s.Path[1] == kind.AlarmSend: // one answer for the whole project
				send = fmt.Sprintf("Whether alarms send messages: %s.\n", policyText(s, envs))
			default:
				limits += fmt.Sprintf("- %s: %s is %s\n", codeSpan(d.Name), codeSpan(s.Name), policyText(s, envs))
			}
		}
	}
	if send == "" {
		return ""
	}
	text := alarmsText
	if heardLines(defs, "", isStepFunction) != "" {
		text = strings.Replace(text, "\nAn alarm sends one message", jobAlarmsText+"\nAn alarm sends one message", 1)
	}
	out := text + send + placesText(envs, given)
	if limits != "" {
		out += "\nWhen each goes off:\n\n" + limits
	}
	return out
}
