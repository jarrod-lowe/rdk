package generate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

const eventsText = `
## Events of tables

A table that sends events has a function of rdk's, the relay (` + "`table-relay/`" + `), which reads the table's stream. An
event that the bus does not take waits in a queue whose name ends in ` + "`-waiting`" + `, and the relay tries it again. Once
its time is over it goes to the queue whose name ends in ` + "`-unsent`" + `, for 14 days, and an alarm goes off. "Physical names"
has the names of both.

A message there with the attribute ` + "`reason`" + ` says why:

- ` + "`bus-refused`" + `: the bus did not take it in all that time. The relay's log has AWS's answers.
- ` + "`too-large`" + `: the event is over 1,000,000 bytes. The message only says where the change was in the stream.
- ` + "`not-an-event`" + `: something else put a message in the queue of waiting events.
- Any other is of a change that the relay could not read. That is a mistake in rdk, and the message says only where it was.

One without a reason crashed the relay many times. To send events again once the cause is fixed, an administrator
moves the messages to the queue of waiting events. The relay takes them from there, with all of the tries again:

` + "```sh" + `
aws sqs start-message-move-task --source-arn <the unsent queue's ARN> --destination-arn <the waiting queue's ARN>
` + "```" + `

If the cause was a permission, wait some minutes after the change before you do this: AWS can go on refusing for that
long, and an event with a short ` + "`retry_policy`" + ` then goes straight back.

What cannot be sent comes back. Read such a message only if you may see the table's data, and then delete it.

A change stays in the table's stream for 24 hours. **If the relay has not read it by then, it gives no event.**
The two queues go with the table's last event, and with the table. So see that they are empty first.
`

// eventsSection says which tables send which events, and what to do about one that was not sent.
func eventsSection(defs []parse.Definition) string {
	var lines []string
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if sender, ok := k.(kind.EventSender); ok {
			for _, e := range sender.SentEvents(d.Attrs) {
				if e.BySteps() { // see stepEventsSection
					continue
				}
				lines = append(lines, fmt.Sprintf("- %s sends %s to %s, for a row that is %s\n", codeSpan(d.Name), codeSpan(e.Name), codeSpan(e.Bus), strings.Join(e.On, " or ")))
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	slices.Sort(lines)
	return eventsText + "\n" + strings.Join(lines, "")
}
