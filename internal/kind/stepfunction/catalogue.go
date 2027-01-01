package stepfunction

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind/listening"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// catalogueText is the start of the README's section, whose definitions follow.
const catalogueText = "Each runs a job in steps, with AWS Step Functions. The steps are in a file of yours, and a step that fails is tried\n" +
	"again, so what it does must be safe to do twice. After the last try the job fails, and the alarm goes off.\n\n" +
	"- **Pass IDs, not content.** AWS keeps what each step of a standard job got and gave for 90 days, and sends what the\n" +
	"  job got and gave to the account's default event bus.\n" +
	"- **To carry on a failed job** of the type standard, use \"Redrive\" in the Step Functions console, within 14 days. It\n" +
	"  goes on from the step that failed, with the steps as they were when the job started.\n" +
	"- **A running job keeps the steps that it started with,** and calls the newest code of its functions. Before you\n" +
	"  remove or rename a step, keep its method until the old jobs are over.\n" +
	"- **Before you delete a step function, or change its type, stop its jobs.** AWS deletes it only when the last one has\n" +
	"  ended, and a deployment waits 5 minutes for that."

// Catalogue is the README's list of step functions.
func (Kind) Catalogue() (title, item, text string) {
	return "Step functions", "Step function", catalogueText
}

// CatalogueItem is what the README says of one step function.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	runs := "for up to a year"
	if isExpress(attrs) {
		runs = "for up to 5 minutes, with no history: its log group has the errors"
	}
	out := []schema.Fact{{Name: "Steps", Value: textOf(attrs, stepsField), Code: true}, {Name: "Runs", Value: runs}}
	var functions, waiting []string
	for _, c := range callsOf(attrs) {
		if !slices.Contains(functions, c.Function) {
			functions = append(functions, c.Function)
		}
	}
	for _, c := range waitingOf(attrs) {
		waiting = append(waiting, c.Step)
	}
	var uses []string
	for _, d := range directsOf(attrs) {
		if d.Connection != "" && !slices.Contains(uses, d.Connection) {
			uses = append(uses, d.Connection)
		}
	}
	if len(functions) > 0 {
		out = append(out, schema.Fact{Name: "Calls", Value: strings.Join(functions, ", "), Code: true})
	}
	if len(uses) > 0 {
		out = append(out, schema.Fact{Name: "Uses without a function", Value: strings.Join(uses, ", "), Code: true})
	}
	if heard := listening.Heard(attrs); len(heard) > 0 {
		out = append(out, schema.Fact{Name: "Starts a job for", Value: listening.Text(heard)})
	}
	var sends []string
	for _, s := range (Kind{}).SentEvents(attrs) {
		sends = append(sends, s.Name+" to "+s.Bus)
	}
	if len(sends) > 0 {
		out = append(out, schema.Fact{Name: "Sends", Value: strings.Join(sends, ", ")})
	}
	if n := len(StartersOf(attrs)); n > 0 {
		out = append(out, schema.Fact{Name: "Started from outside the project by", Value: fmt.Sprintf("%d: see \"What starts jobs from outside the project\"", n)})
	}
	var extra []string
	for _, s := range extraOf(attrs) {
		for _, a := range s.Actions {
			if !slices.Contains(extra, a) {
				extra = append(extra, a)
			}
		}
	}
	if len(extra) > 0 {
		out = append(out, schema.Fact{Name: "May also, outside rdk", Value: strings.Join(extra, ", "), Code: true})
	}
	if len(waiting) > 0 {
		out = append(out, schema.Fact{Name: "Waits for an answer in", Value: strings.Join(waiting, ", "), Code: true})
	}
	return out
}
