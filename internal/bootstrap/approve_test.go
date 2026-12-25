package bootstrap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	devStatus  = "stack-name acme-dev-rdk-bootstrap --query Stacks[0].StackStatus"
	stagStatus = "stack-name acme-stage-rdk-bootstrap --query Stacks[0].StackStatus"
	devIDs     = "stack-name acme-dev-rdk-bootstrap --query Stacks[0].Outputs[?starts_with(OutputKey, 'Permissions')]"
	stagIDs    = "stack-name acme-stage-rdk-bootstrap --query Stacks[0].Outputs[?starts_with(OutputKey, 'Permissions')]"
	validator  = "accessanalyzer validate-policy"
)

func TestApproval(t *testing.T) {
	queue, both := policyOf(t, queueGrant), policyOf(t, queueGrant, topicGrant)
	have := func(ids string) []rule {
		return []rule{{match: devStatus, out: "CREATE_COMPLETE"}, {match: stagStatus, out: "CREATE_COMPLETE"}, {match: devIDs, out: ids}, {match: stagIDs, out: ids}}
	}
	id := queue.IDs()[0]
	// The same first eight digits, which a person sees, and another statement.
	twin := id[:len(id)-1] + "x"
	if strings.HasSuffix(id, "x") {
		twin = id[:len(id)-1] + "y"
	}
	oneFinding := func(kind string) rule {
		return rule{match: validator, out: `{"findings":[{"findingType":"` + kind + `","issueCode":"CODE","findingDetails":"the detail"}]}`}
	}
	for name, c := range map[string]struct {
		o        options
		rules    []rule
		code     int
		says     []string // in the output, stderr included
		silent   []string
		deployed int // roles stacks, of dev and stage
	}{
		"no permissions": {options{}, nil, 0, nil, []string{"Terraform may do", "permissions"}, 2},
		"new, and no one to ask": {options{permissions: both}, nil, 1,
			[]string{"REACHES, OR MAY REACH, PAST THIS PROJECT", "+ Sns", "on arn:aws:sns:ap-southeast-2:111111111111:alerts", "only if StringLike sns:Endpoint = arn:aws:sqs:ap-southeast-2:111111111111:acme-dev-*", "for jobs (Subscribe): Another team owns the topic", "+ Sqs2d5ea5c1", "KeepPermissions: ", "There is no terminal", "--allow-new"}, []string{"${"}, 0},
		"new, allowed by the option":  {options{permissions: both, args: []string{"--allow-new"}}, nil, 0, []string{"Allowed by --allow-new"}, nil, 2},
		"new, approved":               {options{permissions: queue, answers: "yes\nyes\n"}, nil, 0, []string{"Allow what is marked + in the account workloads-dev (111111111111)?"}, nil, 2},
		"new, refused":                {options{permissions: queue, answers: "y\n"}, nil, 1, []string{"not approved"}, nil, 0},
		"as deployed":                 {options{permissions: queue}, have(id), 0, []string{"are as deployed"}, []string{"Type yes", "+ "}, 2},
		"a twin of the short id":      {options{permissions: queue}, have(twin), 1, []string{"+ Sqs2d5ea5c1", "- Sqs2d5ea5c1", "no terminal"}, []string{"= Sqs2d5ea5c1"}, 0},
		"one more":                    {options{permissions: both}, have(id), 1, []string{"= Sqs2d5ea5c1", "+ Sns"}, []string{"- "}, 0},
		"one fewer":                   {options{permissions: queue}, have(strings.Join(both.IDs(), "\t")), 1, []string{"= Sqs2d5ea5c1", "NO LONGER ASKED FOR", "- Sns", "--allow-removal"}, []string{"+ "}, 0},
		"one fewer is not one more":   {options{permissions: queue, args: []string{"--allow-new"}}, have(strings.Join(both.IDs(), " ")), 1, []string{"--allow-removal when"}, nil, 0},
		"one fewer, allowed":          {options{permissions: queue, args: []string{"--allow-removal"}}, have(strings.Join(both.IDs(), " ")), 0, nil, nil, 2},
		"none left":                   {options{}, have(id), 1, []string{"NO LONGER ASKED FOR", "- Sqs2d5ea5c1"}, nil, 0},
		"an unreadable stack":         {options{permissions: queue}, append([]rule{{match: devIDs, err: "Throttling", rc: 254}}, have(id)...), 1, []string{"cannot read the outputs"}, nil, 0},
		"a malformed list":            {options{permissions: queue}, have("$(x)"), 1, []string{"malformed list"}, nil, 0},
		"AWS finds an error":          {options{permissions: queue, args: []string{"--allow-new"}}, []rule{oneFinding("ERROR")}, 1, []string{"AWS: ERROR CODE: the detail", "correct the definitions"}, nil, 0},
		"AWS finds a warning":         {options{permissions: queue, args: []string{"--allow-new"}}, []rule{oneFinding("SECURITY_WARNING")}, 0, []string{"AWS: SECURITY_WARNING CODE: the detail"}, nil, 2},
		"AWS does not answer":         {options{permissions: queue, args: []string{"--allow-new"}}, []rule{{match: validator, err: "AccessDenied", rc: 254}}, 0, []string{"AWS could not check the policy: AccessDenied"}, nil, 2},
		"a list without the template": {options{permissions: queue, args: []string{"--allow-new"}, spoil: func(dir string) error { return os.WriteFile(filepath.Join(dir, "roles.yaml"), rolesTemplate, 0o644) }}, nil, 1, []string{"do not have the same permissions"}, nil, 0},
		"a template without the list": {options{permissions: queue, args: []string{"--allow-new"}, spoil: func(dir string) error {
			return os.Rename(filepath.Join(dir, "../permissions.json"), filepath.Join(dir, "x"))
		}}, nil, 1, []string{"do not have the same permissions"}, nil, 0},
		"the options and a deployment": {options{permissions: queue, args: []string{"--allow-new", "github.com/Acme-Org/acme", "--allow-removal"}}, nil, 0, nil, nil, 2},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, c.o, c.rules...)
			out := r.stdout + r.stderr
			if r.code != c.code {
				t.Errorf("exit %d, want %d:\n%s", r.code, c.code, out)
			}
			for _, want := range c.says {
				if !strings.Contains(out, want) {
					t.Errorf("no %q in:\n%s", want, out)
				}
			}
			for _, not := range c.silent {
				if strings.Contains(out, not) {
					t.Errorf("%q in:\n%s", not, out)
				}
			}
			if n := strings.Count(r.calls, "--template-file roles.yaml"); n != c.deployed {
				t.Errorf("%d roles stacks deployed, want %d", n, c.deployed)
			}
		})
	}
}

// Each environment is asked about on its own, and what AWS checks is the policy
// that environment gets.
func TestApprovalIsForOneEnvironment(t *testing.T) {
	r := runWith(t, options{permissions: policyOf(t, queueGrant), answers: "yes\nno\n"})
	if r.code == 0 || strings.Count(r.calls, "--template-file roles.yaml") != 1 {
		t.Errorf("exit %d; calls:\n%s", r.code, r.calls)
	}
	dev := r.params["permissions-dev.json"]
	if !strings.Contains(dev, "arn:aws:sqs:*:*:acme-dev-*") || strings.Contains(dev, "${") {
		t.Errorf("AWS is asked about %s", dev)
	}
	for _, call := range strings.Split(r.calls, "\n") {
		for _, paid := range []string{"check-no-new-access", "check-access-not-granted", "check-no-public-access"} {
			if strings.Contains(call, paid) {
				t.Errorf("a check that costs money: %s", call)
			}
		}
	}
}

// Text from a definition is shown and never run or read as something else.
func TestApprovalShowsHostileText(t *testing.T) {
	const reason = "`touch pwned` $(touch pwned) \\\\n '; #\" %s [x](y) é漢"
	policy := policyOf(t, "  - {Effect: Allow, Action: \"sns:Publish\", Resource: \"arn:aws:sns:*:*:a'b;$x\", without_tags: \""+strings.ReplaceAll(strings.ReplaceAll(reason, `\`, `\\`), `"`, `\"`)+"\"}\n")
	r := runWith(t, options{permissions: policy, args: []string{"--allow-new"}})
	if r.code != 0 || !strings.Contains(r.stdout, "for jobs: "+reason) || !strings.Contains(r.stdout, "arn:aws:sns:*:*:a'b;$x") {
		t.Errorf("exit %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
	text, err := RolesTemplate(policy)
	if err != nil {
		t.Fatal(err)
	}
	if got := at(t, parseYAML(t, string(text)), "Resources.Permissions.Properties.PolicyDocument.Statement.0.Resource"); got != "arn:aws:sns:*:*:a'b;$x" {
		t.Errorf("the template has %v", got)
	}
}
