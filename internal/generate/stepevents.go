package generate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// What a project gets for events of step functions, and for what starts them from outside. It is only in a README that
// needs it.

const jobAlarmsText = `- A step function that gets events from a bus has two more: for records of events that started no job
  (` + "`" + `alarm.undelivered` + "`" + `), and for events in 5 minutes that AWS could not leave a record of (` + "`" + `alarm.unrecorded` + "`" + `).
`

const startersUncheckedText = "- What starts a job from outside the project, which the `starters` of a step function name. rdk cannot know of what\n  classification the input is that they give.\n"

const jobEventsText = `
## Events that start jobs

A step function that connects to an event bus with ` + "`" + `events` + "`" + ` has a subscriber there for each such entry. AWS does the
tests of its filter, and starts one job for each event that passes. The job's input is the event:

` + "```" + `json
{ "event": "<its name>", "change": "<added, changed, removed, expired or sent>", "id": "<id>", "time": "<when>", "data": { } }
` + "```" + `

- ` + "`" + `data` + "`" + ` is what is in the event. A step reads it as ` + "`" + `{% $states.input.data.accountId %}` + "`" + `.
- ` + "`" + `change` + "`" + ` is what happened to the table's row, or ` + "`" + `sent` + "`" + ` for an event that a step sent.
- **A job can start twice for one event,** with the same ` + "`" + `id` + "`" + `, and events can come in any order. If that would do harm, let
  the first step write the ` + "`" + `id` + "`" + ` to a table with ` + "`" + `attribute_not_exists` + "`" + ` as its ` + "`" + `ConditionExpression` + "`" + `, and end the job if it is
  there already.
- A job that started and then failed has an alarm of its own. AWS does not start it again.
`

// jobWords makes of what is said of a queue what holds for a step function.
var jobWords = strings.NewReplacer(
	"Test it in the `refine` of the table's event, which compares all digits.", "For a table's event, test it in `refine`, which compares all digits.",
	"### Events that were not delivered", "### Events that started no job",
	"<the queue's name in AWS>-replay", "<the step function's name in AWS>-replay",
	"  --invoke-configuration file://invoke.json", "  --batch-configuration MaxBatchSize=1,MaxBatchWindowInSeconds=0 \\\n  --invoke-configuration file://invoke.json",
	"as EventBridge may use the queue's role for no other. It is the queue's name, and not that of\n  the queue with the records.", "as EventBridge may use the step function's role for no other.",
	"See that they are in the queue, or that the function's log has them.", "See that the jobs are there.",
	"Some of the events then come twice.", "Some of the events then start a second job.",
	"The queue of records goes with the queue's last connection to a bus, and with the queue.", "The queue of records goes with the step function's last entry with `events`, and with the step function.",
)

// jobEventsAsQueues is in the place of that in a project whose queues get events too.
const jobEventsAsQueues = `
What "Events that queues get" says of subscribers, of numbers and of events that were not delivered holds here too. To send
some again, these are other in its command:

- The name is ` + "`" + `<the step function's name in AWS>-replay` + "`" + `.
- It needs one more line: ` + "`" + `--batch-configuration MaxBatchSize=1,MaxBatchWindowInSeconds=0` + "`" + `.
- Each event starts a job, also if it has started one before.
`

func isStepFunction(d parse.Definition) bool { return d.Kind == stepfunction.Name }

// jobEventsSection says which events start jobs, and what to do about one that did not.
func jobEventsSection(defs []parse.Definition) string {
	lines := heardLines(defs, "starts a job for", isStepFunction)
	if lines == "" {
		return ""
	}
	rest := jobEventsAsQueues
	if gotEventsSection(defs) == "" {
		rest = jobWords.Replace(subscribersText + undeliveredText)
	}
	return jobEventsText + rest + "\n" + lines
}

const stepEventsText = `
## Events that steps send

A step that sends an event writes only what is in it. rdk adds the event's name, ` + "`" + `sent` + "`" + ` as its ` + "`" + `change` + "`" + `, an ` + "`" + `id` + "`" + ` and the time
at which the step began. Queues and step functions get it as they get an event of a table.

- **If the bus does not take the event, the step fails,** and is tried again as its ` + "`" + `Retry` + "`" + ` says, or as rdk's. AWS counts the
  call as a success then, so rdk puts a test in the step's ` + "`" + `Output` + "`" + `. The error is ` + "`" + `States.QueryEvaluationError` + "`" + `.
- **The ` + "`" + `id` + "`" + ` is the same for each try of a step,** so what listens can tell that it has the event already. After a redrive it can
  be another, as AWS does not say that the time at which a step began stays the same then. In a ` + "`" + `Map` + "`" + ` whose items can be the
  same, give each its number with ` + "`" + `ItemSelector` + "`" + `, or two events can have one ` + "`" + `id` + "`" + `.

`

// stepEventsSection says which steps functions send which events.
func stepEventsSection(defs []parse.Definition) string {
	var lines []string
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if sender, ok := k.(kind.EventSender); ok {
			for _, e := range sender.SentEvents(d.Attrs) {
				if e.BySteps() {
					lines = append(lines, fmt.Sprintf("- %s sends %s to %s\n", codeSpan(d.Name), codeSpan(e.Name), codeSpan(e.Bus)))
				}
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	slices.Sort(lines)
	return stepEventsText + strings.Join(lines, "")
}

const startersText = `
## What starts jobs from outside the project

rdk makes one role for each of the ` + "`" + `starters` + "`" + ` of a step function. It can start jobs of that step function and do nothing else,
and only that one rule or role can use it. **No administrator is asked to approve a starter: the review of the change to the
definition is all there is.** rdk does not know what they send either, so the steps must not trust the input more than they
would trust whoever owns the rule or the role.

- **For a rule,** its owner sets the role on the rule's target. In the EventBridge console that is the target's "Execution role",
  with "Use existing role". Or, with the two ARNs and a target in a file:

  ` + "```" + `sh
  aws iam get-role --role-name <role> --query Role.Arn --output text
  aws events put-targets --rule <rule> --event-bus-name <bus, or default> --targets file://targets.json
  ` + "```" + `

  The file is ` + "`" + `[{ "Id": "job", "Arn": "<the step function's ARN>", "RoleArn": "<the role's ARN>" }]` + "`" + `. Whoever does it needs
  ` + "`" + `iam:PassRole` + "`" + ` for the role. The job's input is then the whole event of the rule, unless the target says otherwise.
- **For a role,** whatever has it switches to rdk's role, and starts a job with that. In another account it also needs leave of
  its own for ` + "`" + `sts:AssumeRole` + "`" + ` on rdk's role. The role must be there before the deployment. If someone deletes it and makes it
  again, AWS does not take the new one until rdk's role has been changed too.

  ` + "```" + `sh
  aws sts assume-role --role-arn <the role's ARN> --role-session-name start
  aws stepfunctions start-execution --state-machine-arn <the step function's ARN> --input '{}'
  ` + "```" + `
`

// startersSection says, for each environment, which role is for which starter.
func startersSection(defs []parse.Definition, envs []naming.Environment, names naming.Table) string {
	var b strings.Builder
	for _, e := range envs {
		var lines []string
		for _, d := range defs {
			for _, s := range stepfunction.StartersOf(d.Attrs) {
				name, _ := names.Get(e.Name, d.Name, s.NameInput())
				machine, _ := names.Get(e.Name, d.Name, "name")
				lines = append(lines, fmt.Sprintf("- The %s %s starts %s with the role %s\n", s.Sort, codeSpan(s.For(e.Type)), codeSpan(machine), codeSpan(name)))
			}
		}
		if slices.Sort(lines); len(lines) > 0 {
			b.WriteString("\nIn " + codeSpan(e.Name) + ":\n\n" + strings.Join(lines, ""))
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return startersText + b.String()
}
