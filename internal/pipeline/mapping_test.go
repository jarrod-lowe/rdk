package pipeline

import (
	"fmt"
	"strings"
	"testing"
)

// What rdk denies about mappings has a way round, which AWS's error does not say.
func TestAdviceAboutLambda(t *testing.T) {
	const text = "Error: a Lambda thing: api error AccessDeniedException: User: u is not authorized to perform: %s on resource: %s %s\n\n  with module.jobs.x.y,\n"
	const denied, none = "with an explicit deny in an identity-based policy", "because no identity-based policy allows it"
	for name, c := range map[string]struct{ action, resource, why, want, not string }{
		"a mapping elsewhere": {"lambda:CreateEventSourceMapping", "*", denied, "only a function of this environment", "whatever permissions say"},
		"a changed mapping":   {"lambda:UpdateEventSourceMapping", "arn:aws:lambda:r:1:event-source-mapping:x", denied, "only a function of this environment", "replace_triggered_by"},
		"in another case":     {"lambda:updateeventsourcemapping", "arn:aws:lambda:r:1:event-source-mapping:x", denied, "only a function of this environment", "replace_triggered_by"},
		"not asked for":       {"lambda:CreateEventSourceMapping", "*", none, `add it to permissions in the definition jobs, for example {Effect: Allow, Action: ["lambda:*EventSourceMapping", "lambda:TagResource", "lambda:UntagResource"], Resource: "*"}`, "<ARN>"},
		"a function":          {"lambda:CreateFunction", "arn:aws:lambda:r:1:function:x", none, "a name that begins with var.rdk.name", "add it to permissions"},
		"a mapping's tags":    {"lambda:TagResource", "arn:aws:lambda:r:1:event-source-mapping:x", none, `example {Effect: Allow, Action: ["lambda:*EventSourceMapping", "lambda:TagResource", "lambda:UntagResource"], Resource: "*"}`, `Action: "lambda:TagResource"`},
		"a layer":             {"lambda:PublishLayerVersion", "arn:aws:lambda:r:1:layer:x", none, "rdk cannot let a module make Lambda layers yet", "add it to permissions in"},
		"a layer's version":   {"lambda:deletelayerversion", "arn:aws:lambda:r:1:layer:x:1", none, "rdk cannot let a module make Lambda layers yet", "add it to permissions in"},
		"a layer's tags":      {"lambda:TagResource", "arn:aws:lambda:r:1:layer:x", none, "rdk cannot let a module make Lambda layers yet", "add it to permissions in"},
		"something denied":    {"lambda:RunMicrovm", "*", denied, "whatever permissions say", "add it"},
	} {
		s := newSandbox(t, sample())
		s.write("terraform/jobs/main.tf", "")
		s.set("FAKE_TF_FAIL=apply", "FAKE_TF_STDERR="+s.write("stderr", fmt.Sprintf(text, c.action, c.resource, c.why)), "FAKE_LIST=exact")
		code, out := s.run("apply.sh", "dev")
		if code == 0 || !strings.Contains(out, c.want) || strings.Contains(out, c.not) {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
}
