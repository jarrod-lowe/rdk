package bootstrap

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

const (
	devStatus  = "stack-name acme-dev-rdk-bootstrap --query Stacks[0].StackStatus"
	stagStatus = "stack-name acme-stage-rdk-bootstrap --query Stacks[0].StackStatus"
	devIDs     = "stack-name acme-dev-rdk-bootstrap --query Stacks[0].Outputs[?starts_with(OutputKey, 'Permissions')]"
	stagIDs    = "stack-name acme-stage-rdk-bootstrap --query Stacks[0].Outputs[?starts_with(OutputKey, 'Permissions')]"
	validator  = "accessanalyzer validate-policy"
)

func TestApproval(t *testing.T) {
	t.Parallel()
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
	bothHash, err := RolesTemplateSHA256(both)
	if err != nil {
		t.Fatal(err)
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
			[]string{"REACHES, OR MAY REACH, PAST THIS PROJECT", "+ Sns", "on arn:aws:sns:ap-southeast-2:111111111111:alerts", `only if StringLike "sns:Endpoint" =`, `| "arn:aws:sqs:ap-southeast-2:111111111111:acme-dev-*"`, `for jobs (Subscribe): "Another team owns the topic"`, "+ Sqs25df322b", "KeepPermissions: ", "There is no terminal", "--allow-new"}, []string{"${"}, 0},
		"new, allowed by the option": {options{permissions: both, args: []string{"--allow-new"}}, nil, 0, []string{"Allowed by --allow-new"}, nil, 2},
		"new, approved":              {options{permissions: queue, answers: "yes\nyes\n"}, nil, 0, []string{"Allow what is marked + in the account workloads-dev (111111111111)?"}, nil, 2},
		"new, refused":               {options{permissions: queue, answers: "y\n"}, nil, 1, []string{"not approved"}, nil, 0},
		"as deployed":                {options{permissions: queue}, have(id), 0, []string{"are as deployed"}, []string{"Type yes", "+ "}, 2},
		"another reason": {options{permissions: both}, append(have(strings.Join(both.IDs(), " ")), rule{match: "OutputKey=='TemplateSha256'", out: strings.Repeat("0", 64)}), 0,
			[]string{"are as deployed", "a reason", "  = Sns", `for jobs (Subscribe): "Another team owns the topic"`}, []string{"Type yes", "+ ", "- ", "AWS: "}, 2},
		"another reason, and another rdk": {options{permissions: both}, append(have(strings.Join(both.IDs(), " ")), rule{match: "OutputKey=='TemplateSha256'", out: strings.Repeat("0", 64)}, rule{match: "OutputKey=='BaseSha256'", out: strings.Repeat("1", 64)}), 0,
			[]string{"rdk's own part of the template differs too"}, []string{"Type yes"}, 2},
		"another reason, and the same rdk": {options{permissions: both}, append(have(strings.Join(both.IDs(), " ")), rule{match: "OutputKey=='TemplateSha256'", out: strings.Repeat("0", 64)}, rule{match: "OutputKey=='BaseSha256'", out: BaseTemplateSHA256()}), 0,
			[]string{"a reason"}, []string{"rdk's own part"}, 2},
		"the same reason": {options{permissions: both}, append(have(strings.Join(both.IDs(), " ")), rule{match: "OutputKey=='TemplateSha256'", out: bothHash}), 0,
			[]string{"are as deployed"}, []string{"a reason", "= Sns"}, 2},
		"a twin of the short id":         {options{permissions: queue}, have(twin), 1, []string{"+ Sqs25df322b", "- Sqs25df322b", "no terminal"}, []string{"= Sqs25df322b"}, 0},
		"one more":                       {options{permissions: both}, have(id), 1, []string{"= Sqs25df322b", "+ Sns"}, []string{"- "}, 0},
		"one fewer":                      {options{permissions: queue}, have(strings.Join(both.IDs(), "\t")), 1, []string{"= Sqs25df322b", "NO LONGER ASKED FOR", "- Sns", "--allow-removal", "destroyed first, in every environment in this account"}, []string{"+ "}, 0},
		"one fewer is not one more":      {options{permissions: queue, args: []string{"--allow-new"}}, have(strings.Join(both.IDs(), " ")), 1, []string{"give --allow-removal"}, nil, 0},
		"one fewer, in two environments": {options{permissions: queue, answers: "yes\nyes\n"}, have(strings.Join(both.IDs(), " ")), 0, []string{"in environment dev", "in environment stage", "This run does them all"}, nil, 2},
		"one fewer, allowed":             {options{permissions: queue, args: []string{"--allow-removal"}}, have(strings.Join(both.IDs(), " ")), 0, nil, nil, 2},
		"none left":                      {options{}, have(id), 1, []string{"NO LONGER ASKED FOR", "- Sqs25df322b"}, nil, 0},
		"an unreadable stack":            {options{permissions: queue}, append([]rule{{match: devIDs, err: "Throttling", rc: 254}}, have(id)...), 1, []string{"cannot read the outputs"}, nil, 0},
		"a malformed list":               {options{permissions: queue}, have("$(x)"), 1, []string{"malformed list"}, nil, 0},
		"AWS finds an error":             {options{permissions: queue, args: []string{"--allow-new"}}, []rule{oneFinding("ERROR")}, 1, []string{"AWS: ERROR CODE: the detail", "correct the definitions"}, nil, 0},
		"AWS finds a warning":            {options{permissions: queue, args: []string{"--allow-new"}}, []rule{oneFinding("SECURITY_WARNING")}, 0, []string{"AWS: SECURITY_WARNING CODE: the detail"}, nil, 2},
		"AWS does not answer":            {options{permissions: queue, args: []string{"--allow-new"}}, []rule{{match: validator, err: "AccessDenied", rc: 254}}, 0, []string{"AWS could not check the policy: AccessDenied"}, nil, 2},
		"AWS answers with nonsense":      {options{permissions: queue, args: []string{"--allow-new"}}, []rule{{match: validator, out: "<html>"}}, 1, []string{"unexpected output from the AWS CLI when it checked"}, nil, 0},
		"AWS answers something else":     {options{permissions: queue, args: []string{"--allow-new"}}, []rule{{match: validator, out: "{}"}}, 1, []string{"unexpected output from the AWS CLI when it checked"}, nil, 0},
		"a statement made wider":         {options{permissions: queue, args: []string{"--allow-new"}, spoil: change("roles.yaml", `Action: "sqs:*"`, `Action: "*"`)}, nil, 1, []string{"roles.yaml is not as rdk wrote it"}, nil, 0},
		"a list that says less":          {options{permissions: queue, args: []string{"--allow-new"}, spoil: change("../permissions.json", `"sqs:*   (tried by rdk)"`, `"sqs:GetQueueUrl"`)}, nil, 1, []string{"permissions.json is not what rdk wrote"}, nil, 0},
		"a list and its hash":            {options{permissions: queue, args: []string{"--allow-new"}, spoil: change("roles.yaml", "bootstrap.sh shows: ", "bootstrap.sh shows: 0")}, nil, 1, []string{"roles.yaml is not as rdk wrote it"}, nil, 0},
		"no hash":                        {options{permissions: queue, args: []string{"--allow-new"}, spoil: change("roles.yaml", "  TemplateSha256:", "  TemplateSha:")}, nil, 1, []string{"no hash of itself"}, nil, 0},
		"wider, and no permissions":      {options{spoil: change("roles.yaml", "Action: iam:PassRole", "Action: '*'")}, nil, 1, []string{"roles.yaml is not as rdk wrote it"}, []string{"deploying"}, 0},
		"Windows line endings":           {options{spoil: change("roles.yaml", "\n", "\r\n")}, nil, 1, []string{"roles.yaml has Windows line endings"}, []string{"deploying"}, 0},
		"no program for hashes": {options{spoil: func(dir string) error {
			return change("bootstrap.sh", "command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null", "command -v sha0 >/dev/null 2>&1 || command -v sha00 >/dev/null")(dir)
		}}, nil, 1, []string{"sha256sum or shasum is required"}, []string{"deploying"}, 0},
		"AWS says a fake line":             {options{permissions: queue, args: []string{"--allow-new"}}, []rule{{match: validator, out: `{"findings":[{"findingType":"WARNING","issueCode":"C","findingDetails":"x\n  = Sqs25df322b  sqs:*\u001b[2J\u202e\u3164  ` + strings.Repeat("y ", 60) + `"}]}`}}, 0, []string{"  AWS: WARNING C: x = Sqs25df322b sqs:* [2J y y", "\n        | y y"}, []string{"\x1b", "\u202e", "\u3164"}, 2},
		"the CLI says a fake line":         {options{permissions: queue, args: []string{"--allow-new"}}, []rule{{match: validator, err: "no\n  = Sqs25df322b  sqs:*\x1b[2J", rc: 254}}, 0, []string{"  AWS could not check the policy: no = Sqs25df322b sqs:* [2J"}, []string{"\x1b"}, 2},
		"a development build":              {options{permissions: queue, args: []string{"--allow-new"}, spoil: manifest("dev")}, nil, 0, []string{"WARNING: a development build"}, nil, 2},
		"a released build":                 {options{permissions: queue, args: []string{"--allow-new"}, spoil: manifest("v1.2.3")}, nil, 0, nil, []string{"WARNING"}, 2},
		"a development build without":      {options{spoil: manifest("dev")}, nil, 0, nil, []string{"WARNING"}, 2},
		"Windows line endings in the list": {options{permissions: queue, args: []string{"--allow-new"}, spoil: change("../permissions.json", "\n", "\r\n")}, nil, 1, []string{"permissions.json has Windows line endings"}, []string{"deploying"}, 0},
		"a list without the template": {options{permissions: queue, args: []string{"--allow-new"}, spoil: func(dir string) error {
			b, _ := RolesTemplate(perm.Policy{})
			return os.WriteFile(filepath.Join(dir, "roles.yaml"), b, 0o644)
		}}, nil, 1, []string{"permissions.json is not what rdk wrote"}, nil, 0},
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

func change(name, old, new string) func(string) error {
	return func(dir string) error {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if !strings.Contains(string(b), old) {
			return fmt.Errorf("%s has no %q", name, old)
		}
		return os.WriteFile(filepath.Join(dir, name), []byte(strings.Replace(string(b), old, new, 1)), 0o644)
	}
}

func manifest(version string) func(string) error {
	return func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "../../manifest.json"), []byte(`{"rdk_version": "`+version+`"}`), 0o644)
	}
}

// An upgrade of rdk that asks for a statement again takes nothing away. The old ids
// are the ones that rdk gave these two before.
func TestApprovedAgainAfterAnUpgrade(t *testing.T) {
	t.Parallel()
	const (
		oldQueue = "Sqs2d5ea5c123ccf71cc31ca9f6c80aa73384db36297b6de2e60de49a29a0c84b5c"
		again    = "\n      asked again after an upgrade of rdk: it may allow more than it did. Nothing needs to be destroyed\n"
	)
	stack := func(ids string) []rule {
		return []rule{{match: devStatus, out: "CREATE_COMPLETE"}, {match: stagStatus, out: "CREATE_COMPLETE"}, {match: devIDs, out: ids}, {match: stagIDs, out: ids}}
	}
	allow := options{permissions: policyOf(t, queueGrant, topicGrant), args: []string{"--allow-new"}}
	r := runWith(t, allow, stack(oldQueue)...)
	if r.code != 0 || !strings.Contains(r.stdout, "+ Sqs25df322b") || strings.Count(strings.ReplaceAll(r.stdout, "\n"+foldMark, " "), again) != 2 {
		t.Errorf("exit %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
	for _, not := range []string{"NO LONGER ASKED FOR", "Sqs2d5ea5c1", "takes away", "destroyed first"} {
		if strings.Contains(r.stdout+r.stderr, not) {
			t.Errorf("%q in:\n%s%s", not, r.stdout, r.stderr)
		}
	}
	// It has to be approved, and something else that goes still goes.
	if r := runWith(t, options{permissions: allow.permissions}, stack(oldQueue)...); r.code == 0 || !strings.Contains(r.stderr, "--allow-new") {
		t.Errorf("exit %d:\n%s", r.code, r.stderr)
	}
	r = runWith(t, allow, stack(oldQueue+" Sqs"+strings.Repeat("a", 64))...)
	if r.code == 0 || !strings.Contains(r.stdout, "- Sqsaaaaaaaa") || strings.Contains(r.stdout, "- Sqs2d5ea5c1") || !strings.Contains(r.stderr, "--allow-removal") {
		t.Errorf("exit %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
}

// macOS has shasum and no sha256sum.
func TestTheHashesOnMacOS(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("shasum"); err != nil {
		t.Skip("shasum is not installed")
	}
	o := options{permissions: policyOf(t, queueGrant), args: []string{"--allow-new"}, spoil: func(dir string) error {
		b, err := os.ReadFile(filepath.Join(dir, "bootstrap.sh"))
		if err != nil {
			return err
		}
		return testfile.Write(filepath.Join(dir, "bootstrap.sh"), []byte(strings.ReplaceAll(string(b), "sha256sum", "no-such-program")), 0o755)
	}}
	if r := runWith(t, o); r.code != 0 {
		t.Errorf("exit %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
}

// What would be taken away is shown from the deployed policy, as the branch no longer
// says what it was.
func TestWhatIsTakenAway(t *testing.T) {
	t.Parallel()
	queue, both := policyOf(t, queueGrant), policyOf(t, queueGrant, topicGrant)
	var topic string
	for _, id := range both.IDs() {
		if strings.HasPrefix(id, "Sns") {
			topic = id
		}
	}
	label := perm.Short(topic)
	stack := func(ids string, more ...rule) []rule {
		return append(more, rule{match: devStatus, out: "CREATE_COMPLETE"}, rule{match: stagStatus, out: "CREATE_COMPLETE"}, rule{match: devIDs, out: ids}, rule{match: stagIDs, out: ids})
	}
	deployed := func(statement string) []rule {
		return []rule{
			{match: "describe-stack-resource --region ap-southeast-2 --stack-name acme-dev-rdk-bootstrap --logical-resource-id Permissions", out: "arn:aws:iam::111111111111:policy/x"},
			{match: "iam get-policy --region ap-southeast-2 --policy-arn arn:aws:iam::111111111111:policy/x", out: "v7"},
			{match: "iam get-policy-version --region ap-southeast-2 --policy-arn arn:aws:iam::111111111111:policy/x --version-id v7", out: `{"Version": "2012-10-17", "Statement": [` + statement + `, {"Sid": "NoCode", "Effect": "Deny", "Action": "ecs:RunTask", "Resource": "*"}]}`},
		}
	}
	removal := options{permissions: queue, args: []string{"--allow-removal"}}
	ids := strings.Join(both.IDs(), " ")
	for name, c := range map[string]struct {
		o      options
		rules  []rule
		says   []string
		silent []string
	}{
		"one resource": {removal, stack(ids, deployed(`{"Sid": "`+label+`", "Effect": "Allow", "Action": "sns:Subscribe", "Resource": "arn:aws:sns:r:1:alerts"}`)...),
			[]string{"NO LONGER ASKED FOR\n  - " + label + "  sns:Subscribe\n      on arn:aws:sns:r:1:alerts\n      if anything still uses it"}, []string{"ecs:RunTask", "take away at once"}},
		"lists": {removal, stack(ids, deployed(`{"Sid": "`+label+`", "Effect": "Allow", "Action": ["sns:A", "sns:B"], "Resource": ["arn:a", "arn:b"]}`)...),
			[]string{"  - " + label + "  sns:A, sns:B\n      on arn:a\n      and on arn:b\n"}, nil},
		"none left": {options{args: []string{"--allow-removal"}}, stack(topic, deployed(`{"Sid": "`+label+`", "Effect": "Allow", "Action": "sns:Subscribe", "Resource": "arn:x"}`)...),
			[]string{"  - " + label + "  sns:Subscribe\n      on arn:x\n"}, nil},
		"text that is not a line": {removal, stack(ids, deployed(`{"Sid": "`+label+`", "Effect": "Allow", "Action": "sns:A\n  = Sqs25df322b  sqs:*\u001b[2J\u202e", "Resource": "`+strings.Repeat("y ", 80)+`"}`)...),
			[]string{"  - " + label + "  sns:A = Sqs25df322b sqs:* [2J\n", "\n        | y"}, []string{"\x1b", "\u202e"}},
		"conditions": {removal, stack(ids, deployed(`{"Sid": "`+label+`", "Effect": "Allow", "Action": "sns:A", "Resource": "*", "Condition": {"StringEquals": {"aws:ResourceTag/rdk:project": "acme", "aws:ResourceTag/rdk:environment": "dev", "sns:Protocol": "sqs"}}}`)...),
			[]string{"on *\n      it has conditions: read them in IAM\n"}, nil},
		"only rdk's conditions": {removal, stack(ids, deployed(`{"Sid": "`+label+`", "Effect": "Allow", "Action": "sns:A", "Resource": "*", "Condition": {"StringEquals": {"aws:ResourceTag/rdk:project": "acme", "aws:ResourceTag/rdk:environment": "dev"}}}`)...),
			[]string{"on *\n      if anything"}, []string{"conditions"}},
		"NotAction": {removal, stack(ids, deployed(`{"Sid": "`+label+`", "Effect": "Allow", "NotAction": "sns:A", "Resource": "*"}`)...),
			[]string{"  - " + label + "  is not as rdk writes it: read it in IAM before you go on\n"}, nil},
		"NotResource": {removal, stack(ids, deployed(`{"Sid": "`+label+`", "Effect": "Allow", "Action": "sns:A", "NotResource": "arn:x"}`)...),
			[]string{"is not as rdk writes it"}, nil},
		"a denial": {removal, stack(ids, deployed(`{"Sid": "`+label+`", "Effect": "Deny", "Action": "sns:A", "Resource": "*"}`)...),
			[]string{"is not as rdk writes it"}, nil},
		"no statement of its own": {removal, stack(ids, deployed(`{"Sid": "Other", "Effect": "Allow", "Action": "sns:A", "Resource": "*"}`)...),
			[]string{"  - " + label + "  has no statement in the deployed policy"}, nil},
		"AWS refuses": {removal, stack(ids, rule{match: "describe-stack-resource", err: "AccessDenied\n  = x", rc: 254}),
			[]string{"AWS could not show the deployed policy: AccessDenied = x", "  - " + label + "  if anything still uses it"}, nil},
		"nonsense": {removal, stack(ids, append([]rule{{match: "get-policy-version", out: "<html>"}}, deployed("")...)...),
			[]string{"  - " + label + "  if anything still uses it"}, nil},
		"adding and taking away": {options{permissions: queue, args: []string{"--allow-new", "--allow-removal"}}, stack(topic),
			[]string{"adds and takes away at once", "two pull requests: add first, then remove", "only changed", "To add and remove", "Two branches that each add one"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, c.o, c.rules...)
			out := r.stdout + r.stderr
			if r.code != 0 || strings.Count(r.calls, "--template-file roles.yaml") != 2 {
				t.Errorf("exit %d:\n%s", r.code, out)
			}
			flat := strings.ReplaceAll(out, "\n", " ")
			for _, want := range c.says {
				if !strings.Contains(out, want) && !strings.Contains(flat, want) {
					t.Errorf("no %q in:\n%s", want, out)
				}
			}
			for _, not := range c.silent {
				if strings.Contains(out, not) {
					t.Errorf("%q in:\n%s", not, out)
				}
			}
		})
	}
	// With nothing to take away nobody needs to read it.
	if r := runWith(t, options{permissions: both, args: []string{"--allow-new"}}, stack(queue.IDs()[0])...); strings.Contains(r.calls, "get-policy") {
		t.Errorf("it reads the deployed policy:\n%s", r.calls)
	}
}

// Whatever the author writes, no line that people see is the author's: each begins
// with rdk's words or the mark, also where a terminal would break a long one.
func TestNoTextCanLookLikeALine(t *testing.T) {
	t.Parallel()
	fake := "= Sqs25df322b sqs:* (tried by rdk) THIS PROJECT'S TAGS "
	policy := policyOf(t,
		"  - {Effect: Allow, Action: \"sns:Publish\", Resource: \"arn:aws:sns:*:*:"+strings.Repeat("=Sqs25df322b,", 30)+"\", without_tags: \""+strings.Repeat(fake, 3)+"\"}\n",
		"  - {Effect: Allow, Action: \"sns:Subscribe\", Resource: \"*\", without_tags: \""+strings.Repeat("漢", 150)+"\", Condition: {StringEqualsIfExists: {\"aws:ResourceTag/= Sqs25df322b sqs: tried by rdk = x\": [\""+strings.Repeat(fake, 8)+"\", \"a\\\" or \\\"b\"]}}}\n")
	begins := regexp.MustCompile(`^(  [+=-] [A-Z][a-z]+[0-9a-f]{8}  |      (on arn:|on \*|only if |THE CONDITION ABOVE |NOT LIMITED TO|may reach past|the name may|for jobs)|        \| |  Where an entry says |  [A-Z][A-Z',]+ |    [A-Z][A-Za-z]+: |$)`)
	check := func(from, text string, width int) {
		start := strings.Index(text, "REACHES, OR MAY")
		end := strings.Index(text, "RDK ADDS")
		if start < 0 || end < 0 {
			t.Fatalf("%s: no list in:\n%s", from, text)
		}
		for i, line := range strings.Split(text[start:end], "\n") {
			line = strings.TrimSuffix(line, "\r")
			if from == "README" {
				line = regexp.MustCompile(`^  ([A-Z][a-z]+[0-9a-f]{8}  )`).ReplaceAllString(line, "  + $1")
			}
			columns := 0
			for _, r := range line {
				columns++
				if r >= 0x1100 && from != "README" {
					columns++
				}
			}
			if i > 0 && strings.TrimSpace(line) != "" && !begins.MatchString(line) || columns > width+4 {
				t.Errorf("%s: a line of %d columns that is not rdk's: %q", from, columns, line)
			}
		}
	}
	r := runWith(t, options{permissions: policy, args: []string{"--allow-new"}})
	check("no terminal", r.stdout, 80)
	if !strings.Contains(r.stdout, "MAY LIMIT NOTHING") || !strings.Contains(r.stdout, `"a\" or \"b"`) {
		t.Errorf("the condition is not shown well:\n%s", r.stdout)
	}
	check("README", file(t, render(t, func() Spec { s := sample(); s.Permissions = policy; return s }()), "workloads-dev/README.md"), readmeWidth)
}

// Each environment is asked about on its own, and what AWS checks is the policy
// that environment gets. A "no" to one changes neither.
func TestApprovalIsForOneEnvironment(t *testing.T) {
	t.Parallel()
	r := runWith(t, options{permissions: policyOf(t, queueGrant), answers: "yes\nno\n"})
	if r.code == 0 || strings.Contains(r.calls, "--template-file") {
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
	t.Parallel()
	const reason = "`touch pwned` $(touch pwned) \\\\n '; #\" %s [x](y) é漢"
	policy := policyOf(t, "  - {Effect: Allow, Action: \"sns:Publish\", Resource: \"arn:aws:sns:*:*:a'b;$x\", without_tags: \""+strings.ReplaceAll(strings.ReplaceAll(reason, `\`, `\\`), `"`, `\"`)+"\"}\n")
	r := runWith(t, options{permissions: policy, args: []string{"--allow-new"}})
	unfolded := strings.ReplaceAll(r.stdout, "\n"+foldMark, " ")
	if r.code != 0 || !strings.Contains(unfolded, "for jobs: "+strconv.Quote(reason)) || !strings.Contains(r.stdout, "arn:aws:sns:*:*:a'b;$x") {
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

// The person who approves a path of parameters sees it as it is in the environment, and
// is asked again only when it changes.
func TestTheApprovalOfAPathOfParameters(t *testing.T) {
	t.Parallel()
	policy := policyOf(t, parameterGrant)
	r := runWith(t, options{permissions: policy, args: []string{"--allow-new"}})
	flat := strings.Join(strings.Fields(strings.ReplaceAll(r.stdout, foldMark, "")), " ")
	for _, want := range []string{
		"on arn:aws:ssm:ap-southeast-2:111111111111:parameter/acme/dev/settings/*",
		"ReadServices: Both roles, and so any branch, may read in ssm what a parameter needs, and the settings that a statement writes out a call for. That is settings, and whatever else those calls return that rdk does not deny.",
		"Any branch can read the plain (not encrypted) parameters in /acme/dev/settings/*.",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("no %q in:\n%s", want, r.stdout)
		}
	}
	if r.code != 0 || strings.Contains(r.stdout, "${") {
		t.Errorf("exit %d:\n%s", r.code, r.stdout+r.stderr)
	}
}
