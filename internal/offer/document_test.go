package offer

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/perm"
)

func document(t *testing.T, output, source string) Rendered {
	t.Helper()
	r, err := Document(PolicyDocument{Output: output, Actions: []string{"bedrock:InvokeModel"}, Size: 100}).Render(targetRef)
	if err != nil {
		t.Fatal(err)
	}
	return r.WithSource(source)
}

func TestDocumentIsAFinishedPolicy(t *testing.T) {
	r := document(t, "policy", "fn")
	if err := r.Valid(); err != nil {
		t.Error(err)
	}
	if s, ok := r.Access(); !ok || len(s) != 0 {
		t.Errorf("Access = %v, %v: a consumer would not know that there is a policy", s, ok)
	}
	if d, ok := r.Document(); !ok || d.JSON != "${module.fn.policy}" || d.Size != 100 || len(d.Actions) != 1 {
		t.Errorf("%+v", d)
	}
	if _, ok := r.Policy(); ok {
		t.Error("also a statement")
	}
	// It is only for its own target, and once however often it is asked for.
	for target, want := range map[string]string{"fn": "${module.fn.policy}", "other": ""} {
		if got, err := AccessPolicy(target, []Rendered{r, r}); got != want || err != nil {
			t.Errorf("%s: %q, %v, want %q", target, got, err, want)
		}
	}
	if got := (Document(PolicyDocument{Output: "o", Actions: []string{"a:B"}, Size: 1})).Needs(); got != Principal {
		t.Errorf("Needs = %q", got)
	}
}

// A consumer takes one finished policy from a target, so a second must not be lost.
func TestTwoPoliciesOfOneTargetAreRefused(t *testing.T) {
	access, err := Access([]perm.Statement{{Actions: []string{"sns:Publish"}, Resources: []string{"*"}}}).Render(targetRef)
	if err != nil {
		t.Fatal(err)
	}
	for name, second := range map[string]Rendered{"another document": document(t, "more", "fn"), "statements": access.WithSource("fn")} {
		if got, err := AccessPolicy("fn", []Rendered{document(t, "policy", "fn"), second}); err == nil || !strings.Contains(err.Error(), `"fn"`) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestInvalidDocuments(t *testing.T) {
	for name, d := range map[string]PolicyDocument{
		"a wildcard that limits let through": {Output: "o", Actions: []string{"a:B", "a:*"}, Size: 1, InLimits: true},
		"no output":                          {Actions: []string{"a:B"}, Size: 1},
		"no actions":                         {Output: "o", Size: 1},
		"no size":                            {Output: "o", Actions: []string{"a:B"}},
	} {
		if Document(d).Valid() == nil {
			t.Errorf("%s: valid", name)
		}
	}
}
