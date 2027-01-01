package generate

import (
	"fmt"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// rolloutsSection says how new code of the functions gets its calls in each environment (DD-86). It is empty without
// functions or environments.
func rolloutsSection(envs []naming.Environment, functions []string, given settings.Table) string {
	if len(envs) == 0 || len(functions) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`
## New code of functions

Terraform gives each function that changed a new version, and points the name ` + "`canary`" + ` at it. Callers use the name
` + "`live`" + `, which stays at the old version. After Terraform the pipeline moves their calls to the new one (` + "`canary.sh`" + `), as the
environment's rollout says:

| Environment | Rollout | Share of the calls in each step | Waits |
| --- | --- | --- | --- |
`)
	for _, e := range envs {
		r := given.Rollout(e.Type)
		steps, waits := "all at once", "none"
		if r.Strategy == policy.StrategyCanary {
			all, _ := r.Waits()
			steps, waits = r.Shares()+", and then all", policy.Duration(all)
		}
		b.WriteString(fmt.Sprintf("| `%s` | `%s` | %s | %s |\n", e.Name, r.Name, steps, waits))
	}
	b.WriteString(`
Where it goes step by step, the pipeline looks at this environment's alarms after each wait. Before each wait it runs the scheduled tests
that call an API of this project, on the new versions. If they fail twice, if an alarm goes off, if the steps take more than 45 minutes or if the job is cancelled, every call goes back to the old version and the deployment fails. So ` + "`main`" + `
is then not what runs. The next deployment tries again.

- **Only the functions' code and settings move like this.** Everything else in a deployment reaches everyone at once. The plan on a
  pull request says which functions have new code.
- **A function's first version gets every call,** as there is no other.
- **If the job dies,** the calls stay split. The next deployment puts them back on the old version before it does anything else.
- **Each HTTP API has a second address,** which ends in ` + "`/canary`" + `. It has the same calls, checks and limits, and always leads to the newest version.

**If a fix has to get out although it still fails some tests,** start the pipeline by hand: on GitHub under **Actions**, **rdk**, **Run workflow**,
on ` + "`main`" + `, with the bypass ticked and a reason. In that run new code gets every call at once in every environment, whatever the alarms say, and tests that
fail after a deployment don't keep production from being deployed. The code checks, the check of what a plan deletes, and the approval of
production still hold. Without the tick it is a normal deployment of ` + "`main`" + ` again.

A ` + "`policy/rollout`" + ` in ` + "`rdk/`" + ` changes this. ` + "`rdk explain <function>`" + ` says where each rollout comes from.
`)
	return b.String()
}
