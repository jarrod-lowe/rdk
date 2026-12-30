package bootstrap

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	alarmsStatus = "--stack-name rdk-alarms --query Stacks[0].StackStatus"
	alarmsOutput = "AlarmsVersion"
	topicCall    = "sns get-topic-attributes"
	alarmsDeploy = "cloudformation deploy --region ap-southeast-2 --stack-name rdk-alarms --template-file alarms.yaml"
	theTopic     = "arn:aws:sns:ap-southeast-2:111111111111:rdk-alarms"
	ownTopic     = "arn:aws:sns:ap-southeast-2:333333333333:on-call"
)

// The version keeps an older rdk from undoing what a newer one deployed, for every project
// of the account. When the hash changes, raise AlarmsVersion, here and in alarms.yaml. The
// comments do not count.
func TestAlarmsVersionIsPinnedToTheTemplate(t *testing.T) {
	t.Parallel()
	const version, hash = 1, "f9e5519e27e772ced46db61dbe9be80b93bfcb188bf7b3da60529d02a790088c"
	if got := hashOf(withoutComments(alarmsTemplate)); AlarmsVersion != version || got != hash {
		t.Errorf("version %d with the hash %s, want %d with %s", AlarmsVersion, got, version, hash)
	}
	if got := at(t, parseYAML(t, string(alarmsTemplate)), "Outputs.AlarmsVersion.Value"); got != fmt.Sprint(version) {
		t.Errorf("the output is %v, want %d", got, version)
	}
}

func TestTheTopicForAlarms(t *testing.T) {
	t.Parallel()
	doc := parseYAML(t, file(t, render(t, sample()), "workloads-dev/alarms.yaml"))
	resources := at(t, doc, "Resources").(map[string]any)
	if len(resources) != 2 {
		t.Errorf("%d resources, want the topic and its policy", len(resources))
	}
	for name, r := range resources {
		for _, policy := range []string{"DeletionPolicy", "UpdateReplacePolicy"} {
			if got := r.(map[string]any)[policy]; got != "Retain" {
				t.Errorf("%s of %s is %v: other projects' alarms use it", policy, name, got)
			}
		}
	}
	// No key, as CloudWatch cannot use AWS's own, and nobody's address.
	if got := fmt.Sprint(at(t, doc, "Resources.Topic.Properties")); got != "map[TopicName:rdk-alarms]" {
		t.Errorf("the topic has %s", got)
	}

	var policy struct{ Statement []map[string]any }
	b, err := json.Marshal(at(t, doc, "Resources.TopicPolicy.Properties.PolicyDocument"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("${AWS::Partition}", "aws", "${AWS::Region}", "us-east-1", "${AWS::AccountId}", "111111111111", `"AWS::AccountId"`, `"111111111111"`).Replace(string(b))
	if err := json.Unmarshal([]byte(text), &policy); err != nil {
		t.Fatal(err)
	}
	if len(policy.Statement) != 2 {
		t.Fatalf("%d statements:\n%s", len(policy.Statement), text)
	}
	allow, deny := policy.Statement[0], policy.Statement[1]
	if fmt.Sprint(allow["Principal"]) != "map[Service:cloudwatch.amazonaws.com]" || allow["Effect"] != "Allow" || allow["Action"] != "sns:Publish" {
		t.Errorf("the topic lets in %v", allow)
	}
	for _, c := range []struct {
		name, account, arn string
		want               bool
	}{
		{"an alarm of this account", "111111111111", alarmARN + "payroll-prod-x", true},
		{"another account's alarm", "222222222222", "arn:aws:cloudwatch:us-east-1:222222222222:alarm:x", false},
		{"another account's alarm, by a wrong ARN", "222222222222", alarmARN + "x", false},
		{"what is no alarm", "111111111111", "arn:aws:cloudwatch:us-east-1:111111111111:metric-stream/x", false},
		{"what does not say", "", "", false},
	} {
		k := keys{}
		if c.arn != "" {
			k = keys{"aws:SourceAccount": {c.account}, "aws:SourceArn": {c.arn}}
		}
		if got := conditions(t, allow, request{keys: k}); got != c.want {
			t.Errorf("%s: allowed %v, want %v", c.name, got, c.want)
		}
	}
	if deny["Effect"] != "Deny" || deny["Principal"] != "*" || deny["Action"] != "sns:Publish" || fmt.Sprint(deny["Condition"]) != "map[Bool:map[aws:SecureTransport:false]]" {
		t.Errorf("sending without TLS is not refused: %v", deny)
	}
}

// topics is the sample's deployment with each environment's topic for alarms.
func topics(t *testing.T, of map[string]string) []fakeDeployment {
	t.Helper()
	return []fakeDeployment{theDeployment(t, func(d map[string]any) {
		for env, arn := range of {
			sub(d, "environments", env)["alarm_topic"] = arn
		}
	})}
}

func TestScriptMakesTheTopicOnlyWhereItIsUsed(t *testing.T) {
	t.Parallel()
	own := map[string]string{"dev": ownTopic, "stage": ownTopic}
	r := runWith(t, options{deployments: topics(t, own)})
	if r.code != 0 || strings.Contains(r.calls, "rdk-alarms") || strings.Contains(r.calls, "aws sns") || strings.Contains(r.stdout, "nobody gets") {
		t.Errorf("exit %d, with topics of the user's own:\n%s\n%s", r.code, r.stdout+r.stderr, r.calls)
	}
	// Another account's topic of the same name is not rdk's here.
	own["stage"] = "arn:aws:sns:ap-southeast-2:333333333333:rdk-alarms"
	if r = runWith(t, options{deployments: topics(t, own)}); r.code != 0 || strings.Contains(r.calls, "rdk-alarms") {
		t.Errorf("exit %d, with another account's topic:\n%s\n%s", r.code, r.stdout+r.stderr, r.calls)
	}
	// One environment is enough, and it is made once for both.
	for _, of := range []map[string]string{nil, {"dev": ownTopic}} {
		r = runWith(t, options{deployments: topics(t, of)})
		if r.code != 0 || strings.Count(r.calls, alarmsDeploy) != 1 {
			t.Errorf("exit %d, %v:\n%s\n%s", r.code, of, r.stdout+r.stderr, r.calls)
		}
	}
	if !strings.Contains(r.params["alarms.yaml"], "TopicName: rdk-alarms") || strings.Contains(r.calls, "create-change-set") {
		t.Errorf("deployed %q:\n%s", r.params["alarms.yaml"], r.calls)
	}
	// Only the region that needs it has it.
	two := twoRegions(t)
	two[0].json = strings.Replace(two[0].json, "arn:aws:sns:eu-west-1:111111111111:rdk-alarms", "arn:aws:sns:eu-west-1:333333333333:on-call", 1)
	r = runWith(t, options{deployments: two})
	if r.code != 0 || strings.Count(r.calls, "--stack-name rdk-alarms --template-file") != 1 || !strings.Contains(r.calls, alarmsDeploy) {
		t.Errorf("exit %d:\n%s\n%s", r.code, r.stdout+r.stderr, r.calls)
	}
}

func TestScriptSaysWhenNobodyGetsTheAlarms(t *testing.T) {
	t.Parallel()
	warning := []string{
		"warning: nobody gets the alarms in ap-southeast-2",
		"aws sns subscribe --region ap-southeast-2 --topic-arn " + theTopic + " --protocol email --notification-endpoint '<your address>'",
		"aws sns confirm-subscription --region ap-southeast-2 --topic-arn " + theTopic + " --authenticate-on-unsubscribe true --token '<the token>'",
	}
	present := []rule{{match: alarmsStatus, out: "CREATE_COMPLETE"}, {match: alarmsOutput, out: "1"}}
	for name, c := range map[string]struct {
		rules []rule
		want  []string
		not   string
	}{
		"a new topic":                 {nil, warning, "note: cannot see"},
		"nobody has confirmed":        {append(present, rule{match: topicCall, out: "0"}), warning, "note: cannot see"},
		"someone gets them":           {append(present, rule{match: topicCall, out: "2"}), nil, "gets the alarms"},
		"AWS does not say in the end": {append(present, rule{match: topicCall, do: `[ "$(grep -c 'sns get-topic' "$AWS_CALLS")" -gt 1 ] || { echo 1; exit 0; }`, err: "Throttling", rc: 254}), []string{"note: cannot see whether anyone gets the alarms in ap-southeast-2: Throttling"}, "warning: "},
	} {
		r := runWith(t, options{}, c.rules...)
		if r.code != 0 || !strings.Contains(r.stdout, "is complete") {
			t.Errorf("%s: exit %d:\n%s", name, r.code, r.stdout+r.stderr)
		}
		for _, want := range c.want {
			if _, after, _ := strings.Cut(r.stdout, "is complete"); !strings.Contains(after, want) {
				t.Errorf("%s: want %q at the end of:\n%s", name, want, r.stdout)
			}
		}
		if strings.Contains(r.stdout, c.not) {
			t.Errorf("%s: %q in:\n%s", name, c.not, r.stdout)
		}
		// Who they are is never asked, so it is never shown.
		if strings.Contains(r.calls, "list-subscriptions") || strings.Contains(r.calls, "get-subscription") {
			t.Errorf("%s: it asked who gets the alarms:\n%s", name, r.calls)
		}
	}
}

func TestScriptRunsAgainOverTheTopic(t *testing.T) {
	t.Parallel()
	for version, deploys := range map[string]bool{"1": true, "None": true, "2": false, "10": false} {
		r := runWith(t, options{}, rule{match: alarmsStatus, out: "UPDATE_COMPLETE"}, rule{match: alarmsOutput, out: version}, rule{match: topicCall, out: "1"})
		if r.code != 0 || strings.Contains(r.calls, alarmsDeploy) != deploys || strings.Contains(r.calls, "create-change-set") {
			t.Errorf("version %s: exit %d:\n%s\n%s", version, r.code, r.stdout+r.stderr, r.calls)
		}
		if strings.Contains(r.stdout, "never downgraded") == deploys {
			t.Errorf("version %s:\n%s", version, r.stdout)
		}
	}
}

// The topic outlives its stack. CloudFormation cannot make it again, so it is imported, and
// the rest of the template, which an import cannot bring, is deployed after that.
func TestScriptTakesATopicWithoutAStack(t *testing.T) {
	t.Parallel()
	r := runWith(t, options{}, rule{match: topicCall, out: "3"})
	if r.code != 0 || !strings.Contains(r.stdout, "the topic is there, and its stack is not") {
		t.Fatalf("exit %d:\n%s", r.code, r.stdout+r.stderr)
	}
	last := 0
	for _, call := range []string{"create-change-set --region ap-southeast-2 --stack-name rdk-alarms --change-set-name adopt-", "wait change-set-create-complete", "execute-change-set --region ap-southeast-2 --stack-name rdk-alarms --change-set-name adopt-", "wait stack-import-complete", alarmsDeploy} {
		i := strings.Index(r.calls, call)
		if i < last {
			t.Errorf("no %q in its place in:\n%s", call, r.calls)
		}
		last = i
	}
	if !strings.Contains(r.calls, "--change-set-type IMPORT") {
		t.Errorf("no import:\n%s", r.calls)
	}
	var topic struct{ Resources map[string]map[string]any }
	if err := json.Unmarshal([]byte(r.params["topic.json"]), &topic); err != nil {
		t.Fatal(err)
	}
	if doc := parseYAML(t, string(alarmsTemplate)); len(topic.Resources) != 1 || fmt.Sprint(topic.Resources["Topic"]) != fmt.Sprint(at(t, doc, "Resources.Topic")) {
		t.Errorf("imports %v, and the template has %v", topic.Resources, at(t, doc, "Resources.Topic"))
	}
	if got := strings.Join(strings.Fields(r.params["import.json"]), ""); got != `[{"ResourceType":"AWS::SNS::Topic","LogicalResourceId":"Topic","ResourceIdentifier":{"TopicArn":"`+theTopic+`"}}]` {
		t.Errorf("imports %s", got)
	}

	for _, step := range []string{"create-change-set", "wait change-set-create-complete", "execute-change-set", "wait stack-import-complete"} {
		r := runWith(t, options{}, rule{match: topicCall, out: "3"}, rule{match: "cloudformation " + step, err: "AWS says why", rc: 255})
		if r.code == 0 || !strings.Contains(r.stderr, "AWS says why") || !strings.Contains(r.stderr, "was not taken into a stack") || !strings.Contains(r.stderr, "delete-stack --region ap-southeast-2 --stack-name rdk-alarms") || strings.Contains(r.calls, alarmsDeploy) {
			t.Errorf("%s: exit %d:\n%s\n%s", step, r.code, r.stderr, r.calls)
		}
	}
}

func TestScriptStopsBeforeAnyChangeForTheTopic(t *testing.T) {
	t.Parallel()
	present := rule{match: alarmsStatus, out: "CREATE_COMPLETE"}
	for name, c := range map[string]struct {
		rules []rule
		want  string
	}{
		"the stack has lost its topic": {[]rule{present}, "the topic rdk-alarms in ap-southeast-2 was deleted, but its stack is still there"},
		"AWS does not say":             {[]rule{{match: topicCall, err: "AccessDenied", rc: 254}}, "cannot look up the topic rdk-alarms in ap-southeast-2: AccessDenied"},
		"AWS says something else":      {[]rule{{match: topicCall, out: "None"}}, "cannot look up the topic rdk-alarms in ap-southeast-2: unexpected output"},
		"the stack failed":             {[]rule{{match: alarmsStatus, out: "ROLLBACK_COMPLETE"}}, "the stack rdk-alarms in ap-southeast-2 failed to create"},
	} {
		if r := runWith(t, options{}, c.rules...); r.code == 0 || !strings.Contains(r.stderr, c.want) || strings.Contains(r.calls, firstDeploy) {
			t.Errorf("%s: exit %d, want %q:\n%s\n%s", name, r.code, c.want, r.stderr, r.calls)
		}
	}
	r := runWith(t, options{}, rule{match: alarmsDeploy, err: "AccessDenied by AWS", rc: 255})
	if r.code == 0 || !strings.Contains(r.stderr, "the stack rdk-alarms in ap-southeast-2 was not deployed. Done before it: rdk-terraform-state in ap-southeast-2, acme-dev-rdk-bootstrap in ap-southeast-2, acme-stage-rdk-bootstrap in ap-southeast-2. Not reached: none.") {
		t.Errorf("exit %d:\n%s", r.code, r.stderr)
	}
}

// The commands for alarms in the README, as a person runs them, in one terminal.
func TestTheReadmesCommandsForAlarms(t *testing.T) {
	t.Parallel()
	readme := file(t, render(t, sample()), "workloads-dev/README.md")
	section := func(from, to string) string {
		_, rest, _ := strings.Cut(readme, from)
		text, _, ok := strings.Cut(rest, to)
		if !ok {
			t.Fatalf("no text between %q and %q", from, to)
		}
		var blocks []string
		for _, b := range regexp.MustCompile("(?s)```sh\n(.*?)```").FindAllStringSubmatch(text, -1) {
			blocks = append(blocks, b[1])
		}
		return strings.Join(blocks, "\n")
	}
	dir := t.TempDir()
	run := func(script string) (string, string) {
		t.Helper()
		calls := filepath.Join(t.TempDir(), "calls")
		if err := os.WriteFile(filepath.Join(dir, "aws"), []byte("#!/bin/sh\necho \"$*\" >>\"$CALLS\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-euc", "account=111111111111\nparams='"+dir+"'\ndeployment='"+dir+"/d.json'\n"+strings.NewReplacer("<a region that needs it>", "ap-southeast-2",
			"<your address>", "someone@example.com", "<the address of the link>", "https://sns.example.com/confirmation.html?TopicArn=x&Token=abc123&Endpoint=y").Replace(script))
		cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "CALLS="+calls)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s\n%s", err, script, out)
		}
		b, _ := os.ReadFile(calls)
		return string(out), string(b)
	}

	two := twoRegions(t)[0].json
	if err := os.WriteFile(filepath.Join(dir, "d.json"), []byte(strings.Replace(two, "arn:aws:sns:eu-west-1:111111111111:rdk-alarms", "arn:aws:sns:eu-west-1:333333333333:rdk-alarms", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, _ := run(section("- A **stack for alarms**", "Template: `alarms.yaml`")); out != "ap-southeast-2\n" {
		t.Errorf("the regions that need the topic are %q", out)
	}
	_, calls := run(section("## Who gets the alarms\n", "### If the stack for alarms was deleted\n"))
	for _, want := range []string{
		"sns get-topic-attributes --region ap-southeast-2 --topic-arn " + theTopic,
		"sns subscribe --region ap-southeast-2 --topic-arn " + theTopic + " --protocol email --notification-endpoint someone@example.com\n",
		"sns confirm-subscription --region ap-southeast-2 --topic-arn " + theTopic + " --token abc123 --authenticate-on-unsubscribe true\n",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("no call %q in:\n%s", want, calls)
		}
	}

	// It imports what the script does.
	_, calls = run(section("### If the stack for alarms was deleted\n", "## What the roles can do"))
	script := runWith(t, options{}, rule{match: topicCall, out: "3"})
	for _, f := range []string{"topic.json", "import.json"} {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err != nil || string(b) != script.params[f] {
			t.Errorf("%v: %s is\n%s\nand the script's\n%s", err, f, b, script.params[f])
		}
	}
	if !strings.Contains(calls, "--change-set-type IMPORT") || !strings.HasSuffix(calls, "wait stack-import-complete --region ap-southeast-2 --stack-name rdk-alarms\n") {
		t.Errorf("the calls are\n%s", calls)
	}
}
