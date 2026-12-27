package kind

import (
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
)

// A kind that asks for a check with no script would fail in every repository that
// uses it, so it fails here.
func TestEveryCheckThatAKindAsksForIsImplemented(t *testing.T) {
	implemented := pipeline.ImplementedChecks()
	asked := 0
	for _, k := range All() {
		c, ok := k.(CodeChecker)
		if !ok {
			continue
		}
		names := c.CodeChecks()
		if len(names) == 0 {
			t.Errorf("%s implements CodeChecker and asks for nothing", k.Name())
		}
		for _, n := range names {
			asked++
			if !slices.Contains(implemented, n) {
				t.Errorf("%s asks for the check %q, which has no script in internal/pipeline/static/scripts/checks", k.Name(), n)
			}
			if n == codecheck.Hook {
				t.Errorf("%s asks for %q, which every repository has", k.Name(), n)
			}
		}
	}
	if asked == 0 {
		t.Error("no kind asks for a check; the test proves nothing")
	}
}

func TestLambdaAsksForTheGoTests(t *testing.T) {
	k, _ := Lookup("lambda")
	c, ok := k.(CodeChecker)
	if !ok || !slices.Contains(c.CodeChecks(), codecheck.GoTest) {
		t.Errorf("lambda does not ask for %s", codecheck.GoTest)
	}
}
