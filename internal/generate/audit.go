package generate

import (
	"fmt"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// auditOf is where the audit reports of an environment go (DD-88), by its type. It is nil if no policy names a place.
func auditOf(given settings.Table, typ string) *pipeline.Audit {
	says := given.Audit(typ)
	if len(says.Address) == 0 {
		return nil
	}
	var out pipeline.Audit
	out.Address, _ = says.Address[0].Value.(string)
	out.WaitSeconds, _ = says.Wait[0].Value.(int)
	out.WhenUnanswered, _ = says.Unanswered[0].Value.(string)
	return &out
}

const auditText = `
## Audit report

The pipeline sends a full report of this project to the system below, and that can refuse a deployment before anything
changes. ` + "`rdk audit`" + ` shows on your own machine what is less safe than rdk's own defaults, and
` + "`rdk audit --log-format=jsonl`" + ` has the whole report. The system is asked three times for each environment:

- **On a pull request.** The plan is still shown. If the system refuses, the job fails.
- **Before a deployment,** and for production after the reviewers approve. If the system refuses, nothing is changed.
- **After it,** to say how it went. That never fails a deployment.

Its messages are on the run, and in the run's summary. The report names every weak point that rdk knows of, and the
account numbers.

`

// auditSection says where the audit reports of each environment go. It is empty if none go anywhere.
func auditSection(envs []naming.Environment, given settings.Table) string {
	var lines string
	for _, e := range envs {
		says := given.Audit(e.Type)
		if len(says.Address) == 0 {
			lines += fmt.Sprintf("- %s: nothing is sent, as no policy names a place for its type\n", codeSpan(e.Name))
			continue
		}
		to := says.Address[0]
		lines += fmt.Sprintf("- %s: %s (%s). It waits up to %s seconds (%s). Without a decision in that time: %s (%s)\n", codeSpan(e.Name), codeSpan(schema.ValueText(to.Value)), entryText(to.Source),
			schema.ValueText(says.Wait[0].Value), sourceText(says.Wait[0].Source), schema.ValueText(says.Unanswered[0].Value), sourceText(says.Unanswered[0].Source))
	}
	if !strings.Contains(lines, "https://") {
		return ""
	}
	return auditText + lines
}
