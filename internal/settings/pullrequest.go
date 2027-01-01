package settings

import (
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
)

// PullRequest is what one setting of a policy/pull-request comes to for environments of one type (DD-87): what
// a pull request does, policy.PullRequestWarn or policy.PullRequestFail.
func (t Table) PullRequest(setting, typ string) string {
	value := fieldIn(policy.PullRequestFields(), setting).RdkDefault
	if says := t.rules.defaultsOf([]string{policy.PullRequest}, setting, typ); len(says) > 0 {
		value = says[0].Value
	}
	does, _ := value.(string)
	return does
}
