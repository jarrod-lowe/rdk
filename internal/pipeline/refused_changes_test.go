package pipeline

import (
	"encoding/json"
	"strings"
	"testing"
)

// fakeCloudControl is an aws that takes a change of a resource, and then says how it went: $FAKE_WENT has one word, and maybe
// a text, for each time that it is asked, and the last is for all others.
const fakeCloudControl = `#!/bin/sh
echo "aws $*" >> "$CALLS"
case "$*" in
*" update-resource "*)
  if [ -n "${FAKE_REFUSED:-}" ]; then echo "An error occurred (AccessDeniedException) when calling the UpdateResource operation: no" >&2; exit 254; fi
  for a in "$@"; do [ "$last" != --patch-document ] || printf '%s\n' "$a" >> "$CALLS.patches"; last=$a; done
  echo token-1 ;;
*" get-resource-request-status "*)
  head -n 1 "$FAKE_WENT"
  [ "$(wc -l < "$FAKE_WENT")" -lt 2 ] || { sed 1d "$FAKE_WENT" > "$FAKE_WENT.new"; mv "$FAKE_WENT.new" "$FAKE_WENT"; } ;;
esac
`

const (
	busPolicyType = "AWS::EventsV2::ResourcePolicy"
	busPolicyAt   = "module.events.aws_cloudcontrolapi_resource.subscribe_policy[0]"
	sharedBusARN  = "arn:aws:events:ap-southeast-2:111111111111:event-busv2/acme-dev-events/1"
)

// cloudControlChange is a resource of the Cloud Control API in a plan, as terraform show -json has it: what was asked for when it was
// last changed, and what AWS has.
func cloudControlChange(t *testing.T, typ, address, id, action, asked, is string) string {
	t.Helper()
	side := map[string]any{"id": id, "type_name": typ, "desired_state": asked, "properties": is}
	change := map[string]any{"actions": []string{action}, "before": side, "after": side}
	switch action {
	case "create":
		change["before"] = nil
	case "delete":
		change["after"] = nil
	}
	b, err := json.Marshal(map[string]any{"address": address, "type": cloudControlType, "change": change})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func changesRepo(t *testing.T, went string) *sandbox {
	t.Helper()
	s := newSandbox(t, sample())
	s.fake("aws", fakeCloudControl)
	s.fake("sleep", "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n")
	s.set("FAKE_WENT=" + s.write("went", went))
	return s
}

func (s *sandbox) patches() string { return strings.TrimSpace(s.file(s.calls + ".patches")) }

const (
	askedPolicy = `{"EventBusArn": "b", "PolicyDocument": {"Version": "2012-10-17", "Statement": [{"Sid": "NotShared", "Effect": "Deny", "Principal": "*", "Action": ["events:CreateSubscriber", "events:UpdateSubscriber"], "Condition": {"ForAnyValue:StringNotEquals": {"events:Metadata/event": ["placed"]}, "Null": {"events:Metadata/event": "true"}}}]}}`
	askedValue  = `{"Version":"2012-10-17","Statement":[{"Sid":"NotShared","Effect":"Deny","Principal":"*","Action":["events:CreateSubscriber","events:UpdateSubscriber"],"Condition":{"ForAnyValue:StringNotEquals":{"events:Metadata/event":["placed"]},"Null":{"events:Metadata/event":"true"}}}]}`
)

// Terraform keeps a change that AWS refused as if it was done. So what counts is what AWS has, however it writes that.
func TestRefusedChangesOfABusPolicy(t *testing.T) {
	t.Parallel()
	// As AWS gives it back: a list of one as that one, lists in another order, and more beside it.
	const same = `{"EventBusArn": "b", "RevisionId": "7", "PolicyDocument": {"Statement": {"Principal": "*", "Effect": "Deny", "Sid": "NotShared", "Action": ["events:UpdateSubscriber", "events:CreateSubscriber"], "Condition": {"Null": {"events:Metadata/event": true}, "ForAnyValue:StringNotEquals": {"events:Metadata/event": "placed"}}}, "Version": "2012-10-17"}}`
	more := strings.Replace(same, `"placed"`, `["placed", "paid"]`, 1)
	text := func(properties string) string { // the policy as a text
		var all map[string]any
		if err := json.Unmarshal([]byte(properties), &all); err != nil {
			t.Fatal(err)
		}
		policy, _ := json.Marshal(all["PolicyDocument"])
		all["PolicyDocument"] = string(policy)
		b, _ := json.Marshal(all)
		return string(b)
	}
	for name, c := range map[string]struct {
		typ, action, is string
		op              string // of the change that AWS gets, or none
	}{
		"the same":                     {busPolicyType, "no-op", same, ""},
		"the same, as a text":          {busPolicyType, "no-op", text(same), ""},
		"an event too many":            {busPolicyType, "no-op", more, "replace"},
		"an event too many, as a text": {busPolicyType, "no-op", text(more), "replace"},
		"a condition too many":         {busPolicyType, "no-op", strings.Replace(same, `"Null": {`, `"Bool": {"x": "true"}, "Null": {`, 1), "replace"},
		"one statement less":           {busPolicyType, "no-op", `{"EventBusArn": "b", "PolicyDocument": {"Version": "2012-10-17", "Statement": []}}`, "replace"},
		"no policy in it":              {busPolicyType, "no-op", `{"EventBusArn": "b"}`, "add"},
		// Terraform sends only what is new since the last one, so AWS has to have that.
		"another change now": {busPolicyType, "update", more, "replace"},
		"made now":           {busPolicyType, "create", more, ""},
		"deleted now":        {busPolicyType, "delete", more, ""},
		"a user pool":        {"AWS::Cognito::UserPool", "no-op", more, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := changesRepo(t, "IN_PROGRESS\tNone\nSUCCESS\tNone\n")
			plan := s.write("p.json", planOf(cloudControlChange(t, c.typ, busPolicyAt, sharedBusARN, c.action, askedPolicy, c.is)))
			code, out := s.run("refused-changes.sh", "dev", plan)
			if code != 0 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if c.op == "" {
				if s.log() != "" || out != "" {
					t.Errorf("there was nothing to do: %s\n%s", s.log(), out)
				}
				return
			}
			if want := `[{"op":"` + c.op + `","path":"/PolicyDocument","value":` + askedValue + `}]`; s.patches() != want {
				t.Errorf("AWS got %s\nand not %s", s.patches(), want)
			}
			mustContain(t, "calls", s.log(), "cloudcontrol update-resource --type-name "+busPolicyType+" --identifier "+sharedBusARN, "--region ap-southeast-2", "--request-token token-1")
			mustContain(t, "message", out, "AWS did not have all of "+busPolicyAt, "somebody changed it since", "in place")
		})
	}
}

// A deployment does not go on while AWS has something else.
func TestAChangeThatIsRefusedAgainStopsTheDeployment(t *testing.T) {
	t.Parallel()
	other := strings.Replace(askedPolicy, `"placed"`, `"paid"`, 1)
	for name, c := range map[string]struct{ env, went, says string }{
		"at once":    {"FAKE_REFUSED=yes", "", "AccessDeniedException"},
		"afterwards": {"X=", "IN_PROGRESS\tNone\nFAILED\tThe event bus is being modified concurrently\n", "The event bus is being modified concurrently"},
		"never done": {"X=", "IN_PROGRESS\tNone\n", "AWS has not finished it"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := changesRepo(t, c.went)
			s.set(c.env, "FAKE_PLAN_JSON="+s.write("p.json", planOf(cloudControlChange(t, busPolicyType, busPolicyAt, sharedBusARN, "no-op", askedPolicy, other))))
			code, out := s.run("apply.sh", "dev")
			if code == 0 {
				t.Errorf("it went on\n%s", out)
			}
			mustContain(t, "message", out, "::error::", busPolicyAt, c.says, "Run this job again")
			mustNotContain(t, "calls", s.log(), "terraform apply")
			noPlansLeft(t, s)
		})
	}
}

func TestApplyPutsRefusedChangesRightFirst(t *testing.T) {
	t.Parallel()
	s := changesRepo(t, "SUCCESS\tNone\n")
	s.set("FAKE_PLAN_JSON=" + s.write("p.json", planOf(cloudControlChange(t, busPolicyType, busPolicyAt, sharedBusARN, "update", askedPolicy, `{"EventBusArn": "b"}`))))
	if code, out := s.run("apply.sh", "dev"); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	put, apply := strings.Index(s.log(), "update-resource"), strings.Index(s.log(), "terraform apply")
	if put < 0 || apply < put {
		t.Errorf("the calls are\n%s", s.log())
	}
}

// Nor if one of the checks stops the deployment.
func TestRefusedChangesStayAfterARefusedPlan(t *testing.T) {
	t.Parallel()
	s := changesRepo(t, "SUCCESS\tNone\n")
	s.set("FAKE_PLAN_JSON=" + s.write("p.json", planOf(cloudControlChange(t, busPolicyType, busPolicyAt, sharedBusARN, "no-op", askedPolicy, `{"EventBusArn": "b"}`),
		poolChange{typ: cloudControlType, before: "ACTIVE", actions: []string{"delete"}}.json(t))))
	if code, out := s.run("apply.sh", "dev"); code == 0 || s.patches() != "" {
		t.Errorf("exit %d, and AWS got %s\n%s", code, s.patches(), out)
	}
}

func TestRefusedChangesNeedAPlan(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"empty": "", "not JSON": "{hunter2", "no plan": "{}",
		"what AWS has is no JSON": planOf(cloudControlChange(t, busPolicyType, busPolicyAt, sharedBusARN, "no-op", askedPolicy, "hunter2")),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := changesRepo(t, "SUCCESS\tNone\n")
			code, out := s.run("refused-changes.sh", "dev", s.write("p.json", text))
			if code == 0 || s.patches() != "" {
				t.Errorf("exit %d, %s", code, s.patches())
			}
			mustContain(t, "message", out, "::error::", "cannot read the plan for dev")
			mustNotContain(t, "message", out, "hunter2", "jq:")
		})
	}
}

// If AWS never takes what was asked for, such as a policy that it finds wrong, the definition has to be changed. So with a new
// change of the same resource the deployment goes on. What Terraform then sends is only the difference from something that AWS
// does not have, so what AWS has afterwards is compared too.
func TestANewChangeAfterOneThatIsAlwaysRefused(t *testing.T) {
	t.Parallel()
	const old = `{"EventBusArn": "b", "PolicyDocument": {}}`
	state := func(is string) string {
		return `{"format_version": "1.0", "values": {"root_module": {"child_modules": [{"resources": [{"address": "` + busPolicyAt + `", "type": "` + cloudControlType + `", "values": ` +
			mustJSON(t, map[string]string{"id": sharedBusARN, "type_name": busPolicyType, "desired_state": askedPolicy, "properties": is}) + `}]}]}}}`
	}
	for name, c := range map[string]struct {
		after   string // what AWS has after Terraform
		went    string
		patches int
		works   bool
	}{
		"right afterwards":               {askedPolicy, "FAILED\tno such thing\n", 1, true},
		"not right afterwards":           {old, "FAILED\tno such thing\nSUCCESS\tNone\n", 2, true},
		"not right, and it is still not": {old, "FAILED\tno such thing\nFAILED\tnot this either\n", 2, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := changesRepo(t, c.went)
			s.set("FAKE_PLAN_JSON="+s.write("p.json", planOf(cloudControlChange(t, busPolicyType, busPolicyAt, sharedBusARN, "update", askedPolicy, old))),
				"FAKE_STATE_JSON="+s.write("state.json", state(c.after)))
			code, out := s.run("apply.sh", "dev")
			if (code == 0) != c.works || strings.Count(s.patches(), "\n")+1 != c.patches {
				t.Errorf("exit %d, and AWS got %s\n%s", code, s.patches(), out)
			}
			mustContain(t, "message", out, "::warning::", "no such thing")
			mustContain(t, "calls", s.log(), "terraform apply")
			if !c.works {
				mustContain(t, "message", out, "::error::", "not this either")
			}
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
