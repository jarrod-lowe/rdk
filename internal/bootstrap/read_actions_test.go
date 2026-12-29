package bootstrap

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/perm"
)

//go:embed testdata/read_actions.txt
var readActions string

// readAction is a line of testdata/read_actions.txt, which says what each class means.
type readAction struct{ name, class string }

func classified(t *testing.T) []readAction {
	t.Helper()
	var out []readAction
	seen := map[string]bool{}
	for line := range strings.Lines(readActions) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, rest, _ := strings.Cut(line, " ")
		class, why, _ := strings.Cut(rest, " ")
		if !slices.Contains([]string{"settings", "open", "refused", "named"}, class) || (why != "") != (class == "open") {
			t.Errorf("%q is not an action and its class, with a reason only for an open one", line)
		}
		if seen[strings.ToLower(name)] {
			t.Errorf("%s is there twice", name)
		}
		seen[strings.ToLower(name)] = true
		out = append(out, readAction{name, class})
	}
	return out
}

func (a readAction) service() string { return strings.SplitN(a.name, ":", 2)[0] }

// readVerb is what the policy's wildcards begin with.
var readVerb = regexp.MustCompile(`(?i)^(batchget|describe|get|list)`)

// allOf are the services whose every reading action is in the list.
var allOf = []string{"dynamodb", "iam", "lambda", "logs", "s3", "sqs"}

// The policy, by the list and not by what its own denial says: what returns contents is
// refused to both roles, also where a definition has the whole service, and what a
// deployment needs is not.
func TestEveryReadingActionIsJudged(t *testing.T) {
	t.Parallel()
	listed := classified(t)
	everything := map[string]any{"Effect": "Allow", "Action": []any{"*"}, "Resource": "*"}
	statements := map[string]map[string][]map[string]any{}
	for _, a := range listed {
		svc := a.service()
		if statements[svc] != nil {
			continue
		}
		statements[svc] = map[string][]map[string]any{}
		policy := perm.Policy{Grants: []perm.Grant{{ID: "Svc", Statement: perm.Statement{Actions: []string{svc + ":Any"}, Resources: []string{"*"}}}}}
		text, err := RolesTemplate(policy)
		if err != nil {
			t.Fatal(err)
		}
		doc := parseYAML(t, string(text))
		for _, role := range []string{"PlanRole", "ApplyRole"} {
			statements[svc][role] = append(roleStatements(t, doc, role, byDefault(t, "acme", "dev")), everything)
		}
	}
	for _, a := range listed {
		for role, s := range statements[a.service()] {
			_, deny := verdict(t, s, request{action: a.name, resource: "arn:aws:x:::acme-dev-x"})
			if role == "ApplyRole" && strings.Contains(a.name, "OpenIDConnectProvider") {
				continue // refused to it altogether (Never)
			}
			if deny != (a.class == "refused") {
				t.Errorf("%s: %s is %s, and denied is %v", role, a.name, a.class, deny)
			}
		}
	}
	// What a statement can give both roles by its full name.
	var named []string
	for _, a := range listed {
		if a.class == "named" {
			named = append(named, a.name)
		}
	}
	known := slices.DeleteFunc(perm.OtherReads(), func(a string) bool { return a == "ssm:GetParameter" }) // refused, but for a path
	slices.Sort(known)
	slices.Sort(named)
	if !slices.Equal(slices.Compact(known), named) {
		t.Errorf("perm.OtherReads is\n%q\nand the list has\n%q", known, named)
	}
}

// What the policy lets through or denies is all in the list, so nothing new is there
// that nobody judged, and no denial has a name that AWS has not.
func TestTheReadPolicyHasOnlyWhatIsJudged(t *testing.T) {
	t.Parallel()
	listed := classified(t)
	matches := func(pattern string) bool {
		return slices.ContainsFunc(listed, func(a readAction) bool { return glob(strings.ToLower(pattern), strings.ToLower(a.name)) })
	}
	for _, s := range readStatements(t, rolesDoc(t), byDefault(t, "acme", "dev")) {
		for _, a := range actions(s) {
			svc, _, _ := strings.Cut(a, ":")
			switch {
			case s["Effect"] == "Allow" && strings.Contains(a, "*") && !slices.Contains(allOf, svc):
				t.Errorf("both roles have %s, and the list does not have all of %s", a, svc)
			case s["Effect"] == "Deny" && a != "kms:Decrypt" && !matches(a):
				t.Errorf("%s is denied, and nothing in the list is that", a)
			}
		}
	}
	services := map[string]bool{}
	for _, a := range listed {
		services[a.service()] = true
	}
	n := 0
	for svc := range services {
		for _, a := range perm.Contents(svc) {
			n++
			if !matches(a) {
				t.Errorf("%s is denied, and nothing in the list is that", a)
			}
		}
	}
	if n != perm.CountContents() {
		t.Errorf("the list has services for %d of the %d denials", n, perm.CountContents())
	}
}

// cfn-lint has AWS's list of actions, so a new version of it shows what AWS has added to
// the services that every repository's roles read with a wildcard.
func TestNoReadingActionIsMissing(t *testing.T) {
	t.Parallel()
	lint, err := exec.LookPath("cfn-lint")
	if err != nil {
		t.Skip("cfn-lint is not installed")
	}
	known := map[string]bool{}
	for _, a := range classified(t) {
		known[strings.ToLower(a.name)] = true
	}
	for _, svc := range allOf {
		file := filepath.Join(t.TempDir(), "policy.yaml")
		text := "Resources:\n  P:\n    Type: AWS::IAM::ManagedPolicy\n    Properties:\n      PolicyDocument:\n        Version: \"2012-10-17\"\n        Statement:\n          - {Effect: Allow, Action: \"" + svc + ":rdk\", Resource: \"*\"}\n"
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		out, _ := exec.Command(lint, file, "--format", "json").Output()
		var findings []struct{ Message string }
		if err := json.Unmarshal(out, &findings); err != nil || len(findings) != 1 {
			t.Fatalf("%v:\n%s", err, out)
		}
		n := 0
		for _, m := range regexp.MustCompile(`'([a-z0-9]+)'`).FindAllStringSubmatch(findings[0].Message, -1) {
			if readVerb.MatchString(m[1]) {
				n++
				if !known[svc+":"+m[1]] {
					t.Errorf("AWS has %s:%s, which both roles may do by a wildcard: add it to testdata/read_actions.txt", svc, m[1])
				}
			}
		}
		if n < 5 { // SQS has 6, the fewest of these services
			t.Errorf("cfn-lint names %d reading actions of %s: %.300s", n, svc, findings[0].Message)
		}
	}
}

// The same with AWS's own list for every service, for whoever has it: RDK_ACTIONS is a JSON
// file, [{"prefix": "s3", "privileges": [{"privilege": "GetObject", "access_level": "Read"}]}].
func TestTheListAgainstAWSsOwn(t *testing.T) {
	t.Parallel()
	file := os.Getenv("RDK_ACTIONS")
	if file == "" {
		t.Skip("RDK_ACTIONS is not set")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var services []struct {
		Prefix     string
		Privileges []struct {
			Privilege string
			Level     string `json:"access_level"`
		}
	}
	if err := json.Unmarshal(b, &services); err != nil {
		t.Fatal(err)
	}
	level := map[string]string{}
	for _, s := range services {
		for _, p := range s.Privileges {
			level[s.Prefix+":"+p.Privilege] = cmp.Or(p.Level, "?")
		}
	}
	known := map[string]bool{}
	for _, a := range classified(t) {
		known[a.name] = true
		if l := level[a.name]; l == "" && a.name != "logs:GetLogObject" { // which only AWS's SDK has
			t.Errorf("AWS has no %s", a.name)
		} else if a.class == "named" && l != "Read" && l != "List" {
			t.Errorf("%s is given to a plan, and AWS calls it %q", a.name, l)
		}
	}
	for name := range level {
		svc, action, _ := strings.Cut(name, ":")
		if slices.Contains(allOf, svc) && readVerb.MatchString(action) && !known[name] {
			t.Errorf("%s is not in the list", name)
		}
	}
}
