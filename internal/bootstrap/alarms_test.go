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
	oldStack   = "describe-stacks --region ap-southeast-2 --stack-name rdk-alarms"
	topicCall  = "sns get-topic-attributes"
	alarmsCall = "cloudwatch describe-alarms"
	theTopic   = "arn:aws:sns:ap-southeast-2:111111111111:rdk-alarms" // which older versions of rdk made
	ownTopic   = "arn:aws:sns:ap-southeast-2:333333333333:on-call"
	oldPolicy  = `{"Version":"2012-10-17","Statement":[
{"Sid":"AlarmsOfThisAccount","Effect":"Allow","Principal":{"Service":"cloudwatch.amazonaws.com"},"Action":"sns:Publish","Resource":"` + theTopic + `",
 "Condition":{"ArnLike":{"aws:SourceArn":"arn:aws:cloudwatch:ap-southeast-2:111111111111:alarm:*"},"StringEquals":{"aws:SourceAccount":"111111111111"}}},
{"Sid":"OnlyOverTLS","Effect":"Deny","Principal":"*","Action":"sns:Publish","Resource":"` + theTopic + `","Condition":{"Bool":{"aws:SecureTransport":"false"}}}]}`

	deleteStack = "cloudformation delete-stack --region ap-southeast-2 --stack-name rdk-alarms\ncloudformation wait stack-delete-complete --region ap-southeast-2 --stack-name rdk-alarms\n"
	deleteTopic = "sns delete-topic --region ap-southeast-2 --topic-arn " + theTopic + "\n"
	theQuestion = "Type yes: "
)

// What AWS says of the old stack and topic, and of the alarms.
func stackThere(status, output string) rule {
	return rule{match: oldStack, out: `{"Stacks":[{"StackStatus":"` + status + `","Outputs":[{"OutputKey":"` + output + `","OutputValue":"1"}]}]}`}
}

func topicThere(policy, subscribers string) rule {
	b, _ := json.Marshal(map[string]any{"Attributes": map[string]string{"Policy": policy, "SubscriptionsConfirmed": subscribers, "TopicArn": theTopic}})
	return rule{match: topicCall, out: string(b)}
}

func alarmsThere(kind, action, to string) rule {
	return rule{match: alarmsCall, out: `{"MetricAlarms":[{"AlarmName":"innocent","AlarmActions":["` + theTopic + `-2"],"OKActions":[]}],"CompositeAlarms":[],"` + kind + `":[{"AlarmName":"payroll-prod-x","` + action + `":["` + to + `"]}]}`}
}

var (
	noAlarms = rule{match: alarmsCall, out: `{"MetricAlarms":[],"CompositeAlarms":[],"LogAlarms":[]}`}
	oldWay   = []rule{stackThere("CREATE_COMPLETE", "AlarmsVersion"), topicThere(oldPolicy, "3"), noAlarms}
)

// carriesOn fails the test unless the script did all else that it does, and asked nobody's name.
func carriesOn(t *testing.T, name string, r result) {
	t.Helper()
	if r.code != 0 || strings.Count(r.calls, firstDeploy) != 3 || !strings.Contains(r.stdout, "is complete") {
		t.Errorf("%s: exit %d:\n%s\n%s", name, r.code, r.stdout+r.stderr, r.calls)
	}
	if strings.Contains(r.calls, "list-subscriptions") || strings.Contains(r.calls, "get-subscription") {
		t.Errorf("%s: it asked who gets the alarms:\n%s", name, r.calls)
	}
}

func TestScriptRemovesTheOldTopicAfterAYes(t *testing.T) {
	t.Parallel()
	capitals := strings.NewReplacer("sns:Publish", "SNS:Publish", `"Principal":"*"`, `"Principal":{"AWS":"*"}`, `"false"`, `false`, `"111111111111"`, `["111111111111"]`).Replace(oldPolicy)
	for name, c := range map[string]struct {
		rules []rule
		says  string
		want  string
	}{
		"both are there":                {oldWay, "Delete the topic and its stack in the account workloads-dev (111111111111)?", deleteStack + deleteTopic},
		"the policy in other words":     {[]rule{oldWay[0], topicThere(capitals, "3"), noAlarms}, "Delete the topic and its stack", deleteStack + deleteTopic},
		"the stack was deleted before":  {oldWay[1:], "Delete the topic in the account", deleteTopic},
		"the topic was deleted by hand": {[]rule{oldWay[0], noAlarms}, "Delete its stack, which is all that is left of it", deleteStack},
	} {
		r := runWith(t, options{answers: "yes\n"}, c.rules...)
		carriesOn(t, name, r)
		if !strings.Contains(r.stdout, c.says) || !strings.Contains(r.stdout, "nothing is left of it in ap-southeast-2") || strings.Contains(r.calls, topicCall) && strings.Contains(c.want, deleteTopic) && !strings.Contains(r.stdout, "Confirmed subscribers: 3. Deleting it ends their subscriptions too") {
			t.Errorf("%s: it does not say %q in\n%s", name, c.says, r.stdout)
		}
		var deletions string
		for _, call := range strings.SplitAfter(r.calls, "\n") {
			if strings.Contains(call, "delete") {
				deletions += call
			}
		}
		if deletions != c.want {
			t.Errorf("%s: it deletes\n%s\nwant\n%s", name, deletions, c.want)
		}
		// The question comes before every change, and the last look after it.
		if first := strings.Index(r.stdout, ": deploying"); first < strings.Index(r.stdout, theQuestion) {
			t.Errorf("%s: the question comes after a change:\n%s", name, r.stdout)
		}
		if strings.LastIndex(r.calls, alarmsCall) < strings.LastIndex(r.calls, firstDeploy) {
			t.Errorf("%s: it does not look at the alarms again:\n%s", name, r.calls)
		}
	}
}

func TestScriptKeepsTheOldTopic(t *testing.T) {
	t.Parallel()
	failing := func(match string) rule { return rule{match: match, err: "AccessDenied\nby AWS", rc: 254} }
	stack, topic := oldWay[0], oldWay[1]
	foreign := "it is not as rdk made it"
	for name, c := range map[string]struct {
		rules []rule
		want  string
	}{
		"an alarm sends to it":                  {[]rule{stack, topic, alarmsThere("MetricAlarms", "AlarmActions", theTopic)}, "alarms still send to it, 1 of them:\n  - payroll-prod-x\n"},
		"one that only says when it is over":    {[]rule{stack, topic, alarmsThere("CompositeAlarms", "OKActions", theTopic)}, "  - payroll-prod-x\n"},
		"one whose name cannot be shown":        {[]rule{stack, topic, {match: alarmsCall, out: `{"MetricAlarms":[{"AlarmName":"\u2800","AlarmActions":["` + theTopic + `"]}],"CompositeAlarms":[],"LogAlarms":[]}`}}, "alarms still send to it, 1 of them:\n  - (a name that cannot be shown)\n"},
		"one on a log":                          {[]rule{stack, topic, alarmsThere("LogAlarms", "InsufficientDataActions", theTopic)}, "  - payroll-prod-x\n"},
		"in use, and its stack is gone":         {[]rule{topic, alarmsThere("CompositeAlarms", "AlarmActions", theTopic)}, "  - payroll-prod-x\n"},
		"another stack of that name":            {[]rule{stackThere("CREATE_COMPLETE", "TopicArn"), topic, noAlarms}, foreign},
		"another topic of that name":            {[]rule{topicThere(`{"Statement":[{"Sid":"__default_statement_ID"}]}`, "1"), noAlarms}, foreign},
		"a policy that lets in another account": {[]rule{stack, topicThere(strings.Replace(oldPolicy, `"aws:SourceAccount":"111111111111"`, `"aws:SourceAccount":["111111111111","222222222222"]`, 1), "1"), noAlarms}, foreign},
		"a policy with more in it":              {[]rule{stack, topicThere(strings.Replace(oldPolicy, `"Statement":[`, `"Statement":[{"Sid":"More","Effect":"Allow","Principal":"*","Action":"sns:Publish","Resource":"x"},`, 1), "1"), noAlarms}, foreign},
		"no policy at all":                      {[]rule{stack, topicThere("", "1"), noAlarms}, foreign},
		"the stack cannot be seen":              {[]rule{failing(oldStack), topic, noAlarms}, "cannot look up its stack: AccessDenied by AWS"},
		"the stack is busy":                     {[]rule{stackThere("DELETE_IN_PROGRESS", "AlarmsVersion"), topic, noAlarms}, "its stack is in the state DELETE_IN_PROGRESS"},
		"no answer about the stack":             {[]rule{{match: oldStack}, topic, noAlarms}, "cannot look up its stack: unexpected output"},
		"the topic cannot be seen":              {[]rule{stack, failing(topicCall), noAlarms}, "cannot look it up: AccessDenied by AWS"},
		"no answer about the topic":             {[]rule{stack, {match: topicCall}, noAlarms}, "cannot look it up: unexpected output"},
		"the alarms cannot be seen":             {[]rule{stack, topic, failing(alarmsCall)}, "cannot look up which alarms send to it: AccessDenied by AWS"},
		"no answer about the alarms":            {[]rule{stack, topic, {match: alarmsCall}}, "cannot look up which alarms send to it: unexpected output"},
		"not all of the alarms":                 {[]rule{stack, topic, {match: alarmsCall, out: `{"MetricAlarms":[],"NextToken":"x"}`}}, "cannot look up which alarms send to it: unexpected output"},
	} {
		r := runWith(t, options{}, c.rules...)
		out := r.stdout
		carriesOn(t, name, r)
		if !strings.Contains(out, "note: rdk-alarms in ap-southeast-2, where older versions of rdk sent alarms, stays as it is: ") || !strings.Contains(out, c.want) || strings.Contains(out, "innocent") {
			t.Errorf("%s: want %q in\n%s", name, c.want, out)
		}
		if strings.Contains(r.calls, "delete") || strings.Contains(out, "to ask on") {
			t.Errorf("%s: it asks, or deletes:\n%s\n%s", name, out, r.calls)
		}
		if c.want == foreign && !strings.Contains(out, "Look into who made it") {
			t.Errorf("%s: no advice in\n%s", name, out)
		}
	}

	// Many alarms are counted.
	var many []string
	for i := range 25 {
		many = append(many, fmt.Sprintf(`{"AlarmName":"a%02d","AlarmActions":["%s"]}`, i, theTopic))
	}
	r := runWith(t, options{}, stack, topic, rule{match: alarmsCall, out: `{"MetricAlarms":[` + strings.Join(many, ",") + `]}`})
	carriesOn(t, "many", r)
	if !strings.Contains(r.stdout, "25 of them") || !strings.Contains(r.stdout, "  - a19\n  and 5 more\n") {
		t.Errorf("many alarms:\n%s", r.stdout)
	}
}

func TestScriptKeepsTheOldTopicWithoutAYes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answers, want string
	}{
		"no":          {"no\n", "rdk-alarms in ap-southeast-2 stays as it is."},
		"nothing":     {"\n", "rdk-alarms in ap-southeast-2 stays as it is."},
		"no terminal": {"", "There is no terminal to ask on, so it stays."},
	} {
		r := runWith(t, options{answers: c.answers}, oldWay...)
		carriesOn(t, name, r)
		if !strings.Contains(r.stdout, c.want) || strings.Contains(r.calls, "delete") {
			t.Errorf("%s: want %q in\n%s\n%s", name, c.want, r.stdout, r.calls)
		}
	}
}

func TestScriptSaysNothingOfATopicThatIsNotThere(t *testing.T) {
	t.Parallel()
	r := runWith(t, options{})
	carriesOn(t, "neither", r)
	if strings.Contains(r.stdout+r.stderr, "rdk-alarms") || strings.Contains(r.calls, alarmsCall) {
		t.Errorf("%s\n%s", r.stdout, r.calls)
	}
}

// The deployment can name the old topic, or a topic of the user's own that has its name.
func TestScriptKeepsATopicThatTheDeploymentNames(t *testing.T) {
	t.Parallel()
	named := options{deployments: []fakeDeployment{theDeployment(t, func(d map[string]any) {
		sub(d, "environments", "stage")["alarm_topic"] = theTopic
		sub(d, "environments", "stage", "stack_parameters")["AlarmTopic"] = theTopic
	})}}
	r := runWith(t, named, oldWay...)
	carriesOn(t, "named", r)
	if !strings.Contains(r.stdout, "names it as alarm_topic, for stage. That works") || strings.Contains(r.stdout, "to ask on") || strings.Contains(r.calls, "delete") {
		t.Errorf("%s\n%s", r.stdout, r.calls)
	}
	r = runWith(t, named, topicThere(`{"Statement":[]}`, "1"), noAlarms)
	carriesOn(t, "their own", r)
	if strings.Contains(r.stdout, "rdk-alarms") || strings.Contains(r.calls, "delete") {
		t.Errorf("their own:\n%s\n%s", r.stdout, r.calls)
	}
}

// The question can be open for long, and AWS can refuse. Neither stops the rest.
func TestTheOldTopicAfterTheYes(t *testing.T) {
	t.Parallel()
	refused := func(match string) rule { return rule{match: match, err: "AccessDenied by AWS", rc: 255} }
	late := alarmsThere("MetricAlarms", "AlarmActions", theTopic)
	late.do = `[ "$(grep -c '` + alarmsCall + `' "$AWS_CALLS")" -gt 1 ] || { echo '{}'; exit 0; }`
	for name, c := range map[string]struct {
		rule rule
		want string
		not  string
	}{
		"an alarm was made meanwhile": {late, "alarms still send to it", "delete"},
		"the stack cannot be deleted": {refused("delete-stack"), "note: the stack rdk-alarms in ap-southeast-2 was not deleted", "delete-topic"},
		"the stack was not deleted":   {refused("wait stack-delete-complete"), "note: the stack rdk-alarms in ap-southeast-2 was not deleted", "delete-topic"},
		"the topic cannot be deleted": {refused("delete-topic"), "note: the topic rdk-alarms in ap-southeast-2 was not deleted", "x x"},
	} {
		r := runWith(t, options{answers: "yes\n"}, append([]rule{c.rule}, oldWay...)...)
		carriesOn(t, name, r)
		if !strings.Contains(r.stdout, c.want) || strings.Contains(r.calls, c.not) || strings.Contains(r.stdout, "nothing is left") {
			t.Errorf("%s: want %q in\n%s\n%s", name, c.want, r.stdout, r.calls)
		}
	}
}

// Each region has its own, and a no to one says nothing of the other.
func TestTheOldTopicInEachRegion(t *testing.T) {
	t.Parallel()
	there := func(region string) []rule {
		in := func(r rule) rule {
			return rule{match: strings.ReplaceAll(r.match, "ap-southeast-2", region), out: strings.ReplaceAll(r.out, "ap-southeast-2", region)}
		}
		topic := in(oldWay[1])
		topic.match += " --region " + region
		return []rule{in(oldWay[0]), topic}
	}
	r := runWith(t, options{deployments: twoRegions(t), answers: "no\nyes\n"}, append(append(there("ap-southeast-2"), there("eu-west-1")...), noAlarms)...)
	if r.code != 0 || strings.Count(r.stdout, theQuestion) != 2 || strings.Contains(r.calls, "delete-topic --region ap-southeast-2") ||
		!strings.Contains(r.calls, "delete-topic --region eu-west-1 --topic-arn arn:aws:sns:eu-west-1:111111111111:rdk-alarms\n") {
		t.Errorf("exit %d:\n%s\n%s", r.code, r.stdout+r.stderr, r.calls)
	}
}

// The commands for alarms in the README, as a person runs them, in one terminal.
func TestTheReadmesCommandsForAlarms(t *testing.T) {
	t.Parallel()
	readme := file(t, render(t, sample()), "workloads-dev/README.md")
	_, rest, _ := strings.Cut(readme, "\n## Who gets the alarms\n")
	text, _, ok := strings.Cut(rest, "\n### The topic that rdk made before\n")
	if !ok {
		t.Fatal("no text about who gets the alarms")
	}
	script := "account=111111111111\n"
	for _, b := range regexp.MustCompile("(?s)```sh\n(.*?)```").FindAllStringSubmatch(text, -1) {
		script += b[1]
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	fake := `#!/bin/sh
echo "$*" >>"$CALLS"
case "$*" in
*get-caller-identity*) echo arn:aws-us-gov:iam::111111111111:user/x ;;
*create-topic*) echo ` + theTopic + `-new ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-euc", strings.NewReplacer("<a region of this account>", "us-gov-west-1",
		"<your address>", "someone@example.com", "<the address of the link>", "https://sns.example.com/confirmation.html?TopicArn=x&Token=abc123&Endpoint=y").Replace(script))
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "CALLS="+calls)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s\n%s", err, script, out)
	}
	b, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	const on = " --region us-gov-west-1 --topic-arn " + theTopic + "-new "
	for _, want := range []string{
		"sns get-topic-attributes" + on,
		"sns subscribe" + on + "--protocol email --notification-endpoint someone@example.com\n",
		"sns confirm-subscription" + on + "--token abc123 --authenticate-on-unsubscribe true\n",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no call %q in:\n%s", want, b)
		}
	}
	// The policy lets in alarms of this account, and nothing else.
	_, after, _ := strings.Cut(string(b), "sns create-topic --region us-gov-west-1 --name on-call --attributes ")
	var attributes struct{ Policy string }
	if err := json.NewDecoder(strings.NewReader(after)).Decode(&attributes); err != nil {
		t.Fatalf("%v in\n%s", err, b)
	}
	var policy struct{ Statement []map[string]any }
	if err := json.Unmarshal([]byte(attributes.Policy), &policy); err != nil || len(policy.Statement) != 1 {
		t.Fatalf("%v: %s", err, attributes.Policy)
	}
	s := policy.Statement[0]
	if s["Effect"] != "Allow" || s["Action"] != "sns:Publish" || s["Resource"] != "arn:aws-us-gov:sns:us-gov-west-1:111111111111:on-call" || fmt.Sprint(s["Principal"]) != "map[Service:cloudwatch.amazonaws.com]" {
		t.Errorf("the topic lets in %v", s)
	}
	for account, want := range map[string]bool{"111111111111": true, "222222222222": false} {
		if got := conditions(t, s, request{keys: keys{"aws:SourceAccount": {account}}}); got != want {
			t.Errorf("alarms of %s: %v, want %v", account, got, want)
		}
	}
}
