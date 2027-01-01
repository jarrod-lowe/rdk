package schedule

import (
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// catalogueText is the start of the README's section, whose definitions follow.
const catalogueText = "AWS starts each connection of a schedule separately, at most a minute late. In rare cases a run comes twice, or\n" +
	"starts while the last one still goes on, so what it starts must bear that.\n\n" +
	"- **A queue** gets a message. If handling it fails, the queue tries again, and sets it aside at last.\n" +
	"- **A function** gets a run, with the time that it was due. After an error AWS tries twice more, one and then two\n" +
	"  minutes later. Then the run is lost, and the function's alarm goes off.\n" +
	"- **A step function** starts a job, with the message as its input. From then on, the step function's retries and\n" +
	"  alarm count.\n\n" +
	"If AWS cannot start something at all, the schedule's alarm goes off. AWS keeps trying for 24 hours if the reason can\n" +
	"pass, such as a limit. If the role may not start it, that run is lost at once. No alarm tells you of a schedule that is switched off, or that AWS never tried to run.\n\n" +
	"To stop a schedule at once, disable its schedules in the EventBridge Scheduler console. The next deployment\n" +
	"switches them on again, so set `enabled: false` as well."

// Catalogue is the README's list of schedules.
func (Kind) Catalogue() (title, item, text string) { return "Schedules", "Schedule", catalogueText }

// CatalogueItem is what the README says of one schedule.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	name, _ := attrs["name"].(string)
	out := []schema.Fact{{Name: "Runs", Value: inWords(attrs)}}
	var functions, queues, jobs []string
	for _, t := range targetsOf(attrs) {
		switch t.kind {
		case lambda.Name:
			functions = append(functions, t.name)
		case queueName:
			queues = append(queues, t.name)
		case jobName:
			jobs = append(jobs, t.name)
		}
	}
	if len(functions) > 0 {
		out = append(out, schema.Fact{Name: "Starts", Value: strings.Join(functions, ", "), Code: true},
			schema.Fact{Name: "Method", Value: schema.GoName(name), Code: true})
	}
	if len(queues) > 0 {
		out = append(out, schema.Fact{Name: "Sends to", Value: strings.Join(queues, ", "), Code: true})
	}
	if len(jobs) > 0 {
		out = append(out, schema.Fact{Name: "Starts jobs of", Value: strings.Join(jobs, ", "), Code: true})
	}
	return out
}
