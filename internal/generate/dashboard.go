package generate

import (
	"fmt"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// shownBy is a reference to what each definition has for the dashboard, by its name. So Terraform
// makes the dashboard last, and removes it first.
func shownBy(defs []parse.Definition) map[string]any {
	out := map[string]any{}
	for _, name := range namesOf[kind.Shown](defs) {
		out[name] = "${module." + name + "." + kind.OutputDashboard + "}"
	}
	return out
}

// dashboardSection names the dashboard of each environment, and says how to open it. It is empty for a
// project without one.
func dashboardSection(defs []parse.Definition, envs []naming.Environment, names naming.Table) string {
	dashboards := namesOf[kind.Dashboard](defs)
	if len(dashboards) == 0 || len(envs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(dashboardText)
	for _, e := range envs {
		name, _ := names.Get(e.Name, dashboards[0], "name") // rdk apply refuses a second one
		b.WriteString(fmt.Sprintf("- %s: %s\n", codeSpan(e.Name), codeSpan(name)))
	}
	b.WriteString(dashboardOpenText)
	return b.String()
}

const dashboardText = `
## Dashboard

One page shows the project's alarms, those that are on first, and graphs of its CDNs, APIs, functions,
queues, schedules, step functions, scheduled tests and tables for the last 24 hours. It has names and numbers only. Its name in each environment:

`

const dashboardOpenText = `
To open it, log in to the environment's AWS account, open CloudWatch, choose **Dashboards**, and then the
name. It is there in every Region. Whoever may see an account's CloudWatch sees all of its dashboards.

rdk decides what is on the page, and the next deployment undoes a change that someone makes there. For a page
of your own, choose **Actions** and **Save dashboard as**, with a name that does not start as these do.

A dashboard that exists already is never taken over. If AWS has one with a name that a plan would make, and
Terraform's state does not have it, the deployment stops before it changes anything. Find out whose it is
before you do anything to it.
`
