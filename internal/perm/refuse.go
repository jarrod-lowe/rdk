package perm

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// refusedServices are the direct ways to get what no administrator approved, whatever the
// reason given. rdk refuses nothing else by its service or action: a list of what can run
// code or give credentials would never be complete, so the approver is told that instead.
// lib.sh has the same services, for its advice.
var refusedServices = map[string]string{
	"iam":            "it could make a role without the boundary or change the boundary itself, and nothing that is approved here would limit that",
	"cloudformation": "it could change stacks, rdk's own included, and so the boundary itself",
	"sso":            "it could make a role without the boundary, and give it to people",
	"sso-directory":  "it could give people roles without the boundary",
	"identitystore":  "it could give people roles without the boundary",
	"sts":            "it could become another role, and nothing that is approved here would limit that",
}

var (
	// harmless are the actions of IAM that make neither a role nor a policy of the user's.
	// To put a role in an instance profile takes iam:PassRole too.
	harmless = regexp.MustCompile(`(?i)^iam:(CreateServiceLinkedRole|(Create|Delete|Tag|Untag)InstanceProfile|(AddRoleTo|RemoveRoleFrom)InstanceProfile)$`)
	// openToAccess is what a role of the environment may have besides.
	openToAccess = regexp.MustCompile(`(?i)^(sts:|(iam|cloudformation):(get|list|describe))`)
)

// refusal says why rdk never gives an action, or nothing if it may.
func (r rules) refusal(service, action string) string {
	if harmless.MatchString(action) || r.access && openToAccess.MatchString(action) {
		return ""
	}
	return refusedServices[service]
}

// rules is what differs between the deploy role's statements and those that `access`
// puts in the boundary of every other role.
type rules struct {
	holder string // whose policy it is, for a message
	empty  string // what to do about an empty list
	have   string // what to do about an action that is refused
	access bool
}

var (
	deployRules = rules{holder: "the deploy role", empty: "remove it: with no permissions, the deployment has rdk's own",
		have: "remove it: a module can already make roles in this environment's IAM path, with its boundary, and pass them to any service; deploy anything more in another way"}
	accessRules = rules{holder: "the roles of the environment", empty: "remove it, or list what the profile gives",
		have: "remove it; if the module cannot do without it, deploy that part in another way", access: true}
)

var (
	servicePattern = regexp.MustCompile(`^[a-z0-9-]+$`)
	actionPattern  = regexp.MustCompile(`^[A-Za-z0-9*?-]+$`)
)

// service is an action's service.
func service(action string) string { s, _, _ := strings.Cut(action, ":"); return s }

// actions checks a statement's actions, and returns them with the service in lower
// case, sorted, each once whatever its letters' case.
func (c *checker) actions(field string, n Node) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range c.texts(field, n) {
		if a, ok := c.action(field, a); ok && !seen[strings.ToLower(a)] {
			seen[strings.ToLower(a)] = true
			out = append(out, a)
		}
	}
	return sortedSet(out)
}

func (c *checker) action(field, written string) (string, bool) {
	bad := func(code, why, hint string) (string, bool) {
		c.add(code, field, fmt.Sprintf("%s has the action %s: %s", field, quote(written), why), hint)
		return "", false
	}
	if strings.Contains(written, "${") {
		return bad(diag.CodePermissionBadPlaceholder, "an action may hold no ${...}", "write the action out")
	}
	svc, name, ok := strings.Cut(written, ":")
	svc = strings.ToLower(svc)
	if strings.ContainsAny(svc, "*?") {
		return bad(diag.CodePermissionRefused, "the service must be written out", "list each service, as in [sqs:*, sns:*]")
	}
	if !ok || !servicePattern.MatchString(svc) || !actionPattern.MatchString(name) {
		return bad(diag.CodePermissionBadStatement, "it is not an IAM action", "write a service, a colon and an action, such as sqs:SendMessage or sqs:*")
	}
	action := svc + ":" + name
	if why := c.rules.refusal(svc, action); why != "" {
		return bad(diag.CodePermissionRefused, fmt.Sprintf("rdk never gives %s this, whatever the reason: %s", c.rules.holder, why), c.rules.have)
	}
	return action, true
}
