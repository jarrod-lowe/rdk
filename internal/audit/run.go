package audit

import "slices"

// InRun adds what only the run of the pipeline says that makes the report: if somebody started it to bypass the rollout (DD-86).
// It is asked for the environment variables. Anywhere else there is no such run, and nothing is added.
func (r *Report) InRun(getenv func(string) string) {
	if getenv("GITHUB_ACTIONS") != "true" || getenv("GITHUB_EVENT_NAME") != "workflow_dispatch" || getenv("GITHUB_REF") != "refs/heads/main" || getenv("RDK_BYPASS") != "true" {
		return
	}
	x := Bypass{Type: rolloutSkipped, StartedBy: getenv("GITHUB_ACTOR"),
		Run: getenv("GITHUB_SERVER_URL") + "/" + getenv("GITHUB_REPOSITORY") + "/actions/runs/" + getenv("GITHUB_RUN_ID")}
	if why := oneLine(getenv("RDK_BYPASS_REASON")); why != "" {
		x.Reason = &why
	}
	r.Bypasses = append(r.Bypasses, x)
	slices.SortStableFunc(r.Bypasses, func(x, y Bypass) int { return groupOf(x.Type) - groupOf(y.Type) })
}
