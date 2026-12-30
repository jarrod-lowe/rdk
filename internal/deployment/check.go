package deployment

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
)

// View is what Check needs of the definitions: each environment's name and the
// account name its definition uses.
type View struct {
	Environments []ViewEnvironment
	Zones        []ViewZone
}

// ViewEnvironment is one environment definition.
type ViewEnvironment struct {
	Name    string
	Account string // an account name, not a number
}

// Check compares one file with the definitions, and an environment's topic for alarms with its
// region. A file is complete and exact:
// it must give a number for every account name an environment uses and an
// entry for every environment, and nothing else. Each problem names the file
// and the key. Several environments may use one account name, which is
// reported once, and two names may share a number. The result is in a fixed
// order (missing accounts, unused accounts, missing environments, unknown
// environments, topics for alarms, zones, each by name) whatever the order of the view.
func Check(f File, v View) []diag.Diagnostic {
	used := map[string]bool{}    // account name -> an environment uses it
	defined := map[string]bool{} // environment name -> defined
	for _, e := range v.Environments {
		used[e.Account] = true
		defined[e.Name] = true
	}
	var out []diag.Diagnostic
	if (len(f.Accounts) > 0 || len(f.Environments) > 0) && (f.RepositoryID == "" || f.OwnerID == "") {
		out = append(out, idsMissing(f))
	}
	for _, name := range sortedKeys(used) {
		if _, ok := f.Accounts[name]; !ok {
			out = append(out, diag.Diagnostic{
				Code:    diag.CodeDeploymentAccountMissing,
				File:    f.File,
				Field:   "aws.accounts." + name,
				Summary: fmt.Sprintf("the account %q is used by an environment but has no number in aws.accounts", name),
				Hint:    fmt.Sprintf("add %s: \"<12-digit account number>\" under aws.accounts", name),
			})
		}
	}
	for _, name := range sortedKeys(f.Accounts) {
		if !used[name] {
			out = append(out, diag.Diagnostic{
				Code:    diag.CodeDeploymentAccountUnused,
				File:    f.File,
				Field:   "aws.accounts." + name,
				Summary: fmt.Sprintf("aws.accounts gives a number for %q, but no environment uses that account", name),
				Hint:    "remove it, or point an environment's account at it",
			})
		}
	}
	for _, name := range sortedKeys(defined) {
		if _, ok := f.Environments[name]; !ok {
			out = append(out, diag.Diagnostic{
				Code:    diag.CodeDeploymentEnvironmentMissing,
				File:    f.File,
				Field:   "environments." + name,
				Summary: fmt.Sprintf("the environment %q is defined but has no entry in environments, so it has no region", name),
				Hint:    fmt.Sprintf("add %s: {region: <region>} under environments", name),
			})
		}
	}
	for _, name := range sortedKeys(f.Environments) {
		if !defined[name] {
			out = append(out, diag.Diagnostic{
				Code:    diag.CodeDeploymentEnvironmentUnknown,
				File:    f.File,
				Field:   "environments." + name,
				Summary: fmt.Sprintf("environments has an entry for %q, but no environment definition has that name", name),
				Hint:    "remove it, or define the environment",
			})
		}
	}
	for _, name := range sortedKeys(f.Environments) {
		if d, bad := alarmTopicBad(f, name); bad {
			out = append(out, d)
		}
	}
	return append(out, checkZones(f, v)...)
}

// alarmTopicBad is the diagnostic for a topic for alarms that is not in its environment's region
// and partition, which CloudWatch refuses. The schema has checked that it is a topic's ARN.
func alarmTopicBad(f File, name string) (diag.Diagnostic, bool) {
	e := f.Environments[name]
	part := strings.Split(e.AlarmTopic, ":") // arn:<partition>:sns:<region>:<account>:<name>
	if len(part) != 6 || part[1] == pipeline.Partition(e.Region) && part[3] == e.Region {
		return diag.Diagnostic{}, false
	}
	return diag.Diagnostic{
		Code:    diag.CodeDeploymentAlarmTopicRegion,
		File:    f.File,
		Field:   "environments." + name + ".alarm_topic",
		Summary: fmt.Sprintf("the topic for alarms is in %s (%s), but the environment %q is in %s (%s), and an alarm can only send to a topic in its own region", part[3], part[1], name, e.Region, pipeline.Partition(e.Region)),
		Hint:    "name a topic in the environment's region, which may be in another account, or remove alarm_topic to use rdk-alarms, which bootstrap.sh makes",
	}, true
}

// idsMissing is the diagnostic for a file that lists an account or an
// environment but not both of GitHub's ids. The ids are needed then because
// the deployment roles trust GitHub's immutable OIDC subjects, which name the
// repository and its owner by id, so a renamed or recreated repository cannot
// take over a name. A file that lists nothing to deploy needs none.
func idsMissing(f File) diag.Diagnostic {
	repo := f.Path.Repository()
	return diag.Diagnostic{
		Code:  diag.CodeDeploymentIDsMissing,
		File:  f.File,
		Field: "github",
		Summary: "this file lists an account or an environment, so it needs github.repository_id and github.owner_id: " +
			"the deployment roles trust GitHub's immutable OIDC subjects, which name the repository and its owner by id",
		Hint: fmt.Sprintf("look them up with `gh api repos/%[1]s --jq .id` and `gh api repos/%[1]s --jq .owner.id`, and add them, in quotes, to %[2]s as github: {repository_id: \"...\", owner_id: \"...\"}", repo, f.File),
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
