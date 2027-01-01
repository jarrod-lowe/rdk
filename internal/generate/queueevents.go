package generate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// gotEventsText is the queues' own part. The rest holds for a step function too, but for some words (jobEventsText).
const gotEventsText = `
## Events that queues get

A queue that connects to an event bus has a subscriber there for each entry of the connection. AWS does the tests of
its filter, and puts each event that passes in the queue, as the table's ` + "`reshape`" + ` wrote it. The function's code gets that
as ` + "`m.Body`" + `, and beside it ` + "`m.Event`" + `, ` + "`m.Change`" + `, ` + "`m.EventID`" + ` and ` + "`m.HappenedAt`" + `. These four are empty in a message that was
sent to the queue in any other way. An event can come twice, with the same ` + "`m.EventID`" + `, and events can come in any order.
`

const subscribersText = `
A new subscriber gets the events from then on. AWS takes 24 changes of a filter in 24 hours.

AWS compares numbers up to 9,007,199,254,740,992. A larger number, or one with more than about 16 digits, passes no
number test, and nothing says so. Test it in the ` + "`refine`" + ` of the table's event, which compares all digits.

AWS makes and deletes one subscriber of a bus at a time. The pipeline sees to that. If you run Terraform yourself for a
change that takes a subscriber away and makes or changes another, add ` + "`-parallelism=1`" + `. If AWS still says that the bus is being
modified, run it again.
`

const undeliveredText = `
### Events that were not delivered

AWS tries for as long as the ` + "`retry_policy`" + ` says. Then it puts a record in the queue whose name ends in ` + "`-undelivered`" + `, for 14
days, and an alarm goes off. "Physical names" has its name. The record says why (` + "`errorCode`" + `), and has the ids of the
events, and not what is in them. The bus still has the events themselves, until its retention ends.

To send them again once the cause is fixed, an administrator makes a subscriber for only those events, and deletes it
afterwards. In the SQS console, choose the queue, **Send and receive messages**, and **Poll for messages**. Then, with
` + "`busArn`" + ` and ` + "`subscriberArn`" + ` of a record, and a recent AWS CLI (2.44.10 has these commands):

` + "```sh" + `
bus=<busArn>
subscriber=<subscriberArn>
aws eventsv2 describe-subscriber --subscriber-arn "$subscriber" --query InvokeConfiguration --output json >invoke.json
aws eventsv2 describe-subscriber --subscriber-arn "$subscriber" --query OnFailureConfiguration --output json >failure.json
aws eventsv2 create-subscriber --name <the queue's name in AWS>-replay --event-bus-arn "$bus" --type UNORDERED \
  --starting-position POINT_IN_TIME \
  --point-in-time-configuration PointType=TIMESTAMP,StartingPoint=<before the first>,EndPoint=<after the last> \
  --filter-configuration '{"Filters":[{"Scope":"SYSTEM_METADATA","Pattern":"{\"aws:EventId\":[\"<eventId>\",\"<eventId>\"]}"}]}' \
  --invoke-configuration file://invoke.json --on-failure-configuration file://failure.json
` + "```" + `

- The ids and the times are in the record's ` + "`failedMessages`" + `, as ` + "`eventId`" + ` and ` + "`timestamp`" + `. Write a time as
  ` + "`2026-12-31T01:00:00Z`" + `. The last one has to be over.
- The name has to be that one, as EventBridge may use the queue's role for no other. It is the queue's name, and not that of
  the queue with the records.
- A filter has room for about 100 ids. For more, do it again.
- Events of two buses need a subscriber on each. The name can be the same.

The events come within a minute or so. See that they are in the queue, or that the function's log has them. Then delete
the subscriber, with the ARN that ` + "`create-subscriber`" + ` gave, and delete the records:

` + "```sh" + `
aws eventsv2 delete-subscriber --subscriber-arn <the new subscriber's ARN>
` + "```" + `

A second alarm is for events of which AWS could not even leave a record. Nothing says which those were. To find them,
do the same with the time that the alarm is about, and with the filters of the subscriber (` + "`describe-subscriber`" + ` has them)
in place of the ids. Some of the events then come twice.

The queue of records goes with the queue's last connection to a bus, and with the queue. So see that it is empty first.
`

// gotEventsSection says which queues get which events, and what to do about one that was not delivered.
func gotEventsSection(defs []parse.Definition) string {
	lines := heardLines(defs, "gets", func(d parse.Definition) bool { return d.Kind != stepfunction.Name })
	if lines == "" {
		return ""
	}
	return gotEventsText + subscribersText + undeliveredText + "\n" + lines
}

// heardLines is a line for each entry with which one of these definitions gets events.
func heardLines(defs []parse.Definition, does string, which func(parse.Definition) bool) string {
	var lines []string
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		listener, ok := k.(kind.EventListener)
		if !ok || !which(d) {
			continue
		}
		for _, h := range listener.HeardEvents(d.Attrs) {
			var names []string
			for _, name := range h.Events {
				names = append(names, codeSpan(name))
			}
			line := fmt.Sprintf("- %s %s %s from %s", codeSpan(d.Name), does, strings.Join(names, ", "), codeSpan(h.Bus))
			if _, data := h.Patterns(); data != "" {
				line += ", if AWS's filter lets it through: " + codeSpan(data)
			}
			lines = append(lines, line+"\n")
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "")
}
