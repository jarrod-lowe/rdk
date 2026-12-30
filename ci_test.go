package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/testkit"
)

type ciWorkflow struct {
	Jobs map[string]struct {
		If       string
		Needs    []string
		Strategy struct {
			FailFast *bool `yaml:"fail-fast"`
			Matrix   map[string][]any
		}
		ContinueOnError any `yaml:"continue-on-error"`
		Steps           []struct {
			Run             string
			Env             map[string]string
			ContinueOnError any `yaml:"continue-on-error"`
		}
	}
}

func readCI(t *testing.T) ciWorkflow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w ciWorkflow
	if err := yaml.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

// main's rules ask for the job `test` alone, so it has to know of every other job, always
// run, and pass only if each of them did.
func TestTheRequiredJobOfCISumsUpTheOthers(t *testing.T) {
	w := readCI(t)
	var others, results []string
	for name, j := range w.Jobs {
		if j.ContinueOnError != nil {
			t.Errorf("%s can fail without anyone seeing it", name)
		}
		for _, s := range j.Steps {
			if s.ContinueOnError != nil {
				t.Errorf("a step of %s can fail without anyone seeing it", name)
			}
		}
		if name != "test" {
			others = append(others, name)
			if j.If != "" || len(j.Needs) > 0 {
				t.Errorf("%s has if %q and needs %v: it may be skipped, or wait", name, j.If, j.Needs)
			}
		}
	}
	slices.Sort(others)
	for _, name := range others {
		results = append(results, "${{ needs."+name+".result }}")
	}
	j := w.Jobs["test"]
	if j.If != "${{ always() }}" || !slices.Equal(j.Needs, others) || len(j.Steps) != 1 {
		t.Fatalf("test has if %q, needs %v and %d steps, and the other jobs are %v", j.If, j.Needs, len(j.Steps), others)
	}
	if got, want := j.Steps[0].Env["RESULTS"], strings.Join(results, " "); got != want {
		t.Fatalf("RESULTS = %q, want %q", got, want)
	}
	ends := []string{"success", "failure", "cancelled", "skipped", ""}
	for _, one := range ends {
		for _, other := range ends {
			cmd := exec.Command("bash", "-e", "-c", j.Steps[0].Run)
			cmd.Env = append(os.Environ(), "RESULTS="+one+" "+other)
			out, err := cmd.CombinedOutput()
			if want := one == "success" && other == "success"; (err == nil) != want {
				t.Errorf("%q and %q: passed: %v\n%s", one, other, err == nil, out)
			}
		}
	}
}

// CI runs each part of the slow tests, and slowTests names tests that there are.
func TestCIRunsEveryPartOfTheTests(t *testing.T) {
	var want []any
	for part := 1; part <= testkit.Parts; part++ {
		want = append(want, uint64(part))
	}
	j := readCI(t).Jobs["go-test"]
	if got := j.Strategy.Matrix["part"]; !slices.Equal(got, want) {
		t.Errorf("the parts in ci.yml are %v, want %v", got, want)
	}
	passed := 0
	for _, s := range j.Steps {
		if s.Env[testkit.PartVariable] == "${{ matrix.part }}" && strings.HasSuffix(strings.TrimSpace(s.Run), "code-checks.sh --root . go-test") {
			passed++
		}
	}
	if passed != 1 {
		t.Errorf("%d steps of go-test run a part, want 1", passed)
	}

	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	there := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`(?m)^func (Test\w+)\(t `).FindAllSubmatch(b, -1) {
			there[string(m[1])] = true
		}
	}
	for part, tests := range slowTests {
		for _, name := range tests {
			if !there[name] {
				t.Errorf("slowTests has %s in part %d, and there is no such test", name, part)
			}
		}
	}
	// See slowTests: one more, and a test there may have to wait for minutes. The first has two halves.
	if n := len(slowTests[4]); n > 3 || slices.Contains(otherTests, 4) {
		t.Errorf("part 4 has %d of these tests, want 3 at most, and none that is not listed", n)
	}
}
