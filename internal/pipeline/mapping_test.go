package pipeline

import (
	"fmt"
	"strings"
	"testing"
)

// What rdk denies about mappings has a way round, which AWS's error does not say.
func TestAdviceAboutLambda(t *testing.T) {
	t.Parallel()
	const text = "Error: a Lambda thing: api error AccessDeniedException: User: u is not authorized to perform: %s on resource: %s with an explicit deny in an identity-based policy\n\n  with module.jobs.x.y,\n"
	for name, c := range map[string]struct{ action, resource, want, not string }{
		"a mapping elsewhere": {"lambda:CreateEventSourceMapping", "*", "only a function of this environment", "whatever permissions say"},
		"a changed mapping":   {"lambda:UpdateEventSourceMapping", "arn:aws:lambda:r:1:event-source-mapping:x", "only a function of this environment", "replace_triggered_by"},
		"in another case":     {"lambda:updateeventsourcemapping", "arn:aws:lambda:r:1:event-source-mapping:x", "only a function of this environment", "replace_triggered_by"},
		"something denied":    {"lambda:RunMicrovm", "*", "whatever permissions say", "add it"},
	} {
		s := newSandbox(t, sample())
		s.write("terraform/jobs/main.tf", "")
		s.set("FAKE_TF_FAIL=apply", "FAKE_TF_STDERR="+s.write("stderr", fmt.Sprintf(text, c.action, c.resource)), "FAKE_LIST=exact")
		code, out := s.run("apply.sh", "dev")
		if code == 0 || !strings.Contains(out, c.want) || strings.Contains(out, c.not) {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
}
