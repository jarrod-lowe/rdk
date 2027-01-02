package pipeline

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// These tests work out which jobs GitHub would run, from the workflow itself, for every
// way that the jobs before them can end. GitHub's rules that matter here:
//
//   - a job whose `if` calls none of success, failure, always and cancelled runs only if
//     every job it needs, directly or not, succeeded: one that was skipped stops it;
//   - a job that calls one runs when the expression says so.

// expr evaluates the part of GitHub's expression language that the workflow uses.
type expr struct {
	t      *testing.T
	tokens []string
	vars   map[string]string
	funcs  map[string]bool
}

var exprToken = regexp.MustCompile(`'[^']*'|==|!=|&&|\|\||[!()]|[A-Za-z_][\w.-]*`)

func evaluate(t *testing.T, text string, vars map[string]string, funcs map[string]bool) bool {
	t.Helper()
	if rest := strings.TrimSpace(exprToken.ReplaceAllString(text, "")); rest != "" {
		t.Fatalf("cannot read %q in the expression %q", rest, text)
	}
	e := &expr{t: t, tokens: exprToken.FindAllString(text, -1), vars: vars, funcs: funcs}
	got := e.or()
	if len(e.tokens) != 0 {
		t.Fatalf("%q is left of the expression %q", e.tokens, text)
	}
	return got == "true"
}

func (e *expr) peek() string {
	if len(e.tokens) == 0 {
		return ""
	}
	return e.tokens[0]
}

func (e *expr) next() string {
	tok := e.peek()
	if tok == "" {
		e.t.Fatal("the expression ends too early")
	}
	e.tokens = e.tokens[1:]
	return tok
}

func (e *expr) or() string {
	got := e.and()
	for e.peek() == "||" {
		e.next()
		right := e.and()
		got = fmt.Sprint(got == "true" || right == "true")
	}
	return got
}

func (e *expr) and() string {
	got := e.compare()
	for e.peek() == "&&" {
		e.next()
		right := e.compare()
		got = fmt.Sprint(got == "true" && right == "true")
	}
	return got
}

func (e *expr) compare() string {
	got := e.unary()
	switch e.peek() {
	case "==":
		e.next()
		return fmt.Sprint(got == e.unary())
	case "!=":
		e.next()
		return fmt.Sprint(got != e.unary())
	}
	return got
}

func (e *expr) unary() string {
	switch tok := e.next(); {
	case tok == "!":
		return fmt.Sprint(e.unary() != "true")
	case tok == "(":
		got := e.or()
		if e.next() != ")" {
			e.t.Fatal("a bracket is not closed")
		}
		return got
	case tok[0] == '\'':
		return strings.Trim(tok, "'")
	case e.peek() == "(":
		e.next()
		if e.next() != ")" {
			e.t.Fatalf("%s has arguments", tok)
		}
		got, ok := e.funcs[tok]
		if !ok {
			e.t.Fatalf("the function %s is not known", tok)
		}
		return fmt.Sprint(got)
	default:
		got, ok := e.vars[tok]
		if !ok {
			e.t.Fatalf("the value %s is not known", tok)
		}
		return got
	}
}

var statusFunction = regexp.MustCompile(`\b(success|failure|always|cancelled)\(\)`)

type scenario struct {
	event                      string
	first, production, checks  string            // setup's outputs
	tests, browser, typescript string            // so too, and [] if not here
	ends                       map[string]string // how a job ends if it runs; success if not here
	actor, author              string            // someone, if not here
	fork, runCancelled         bool
	branch                     string // main, if not here
	bypass                     bool
}

// play is the result of every job.
func play(t *testing.T, w workflowDoc, s scenario) map[string]string {
	t.Helper()
	results := map[string]string{}
	head := "acme/app"
	if s.fork {
		head = "other/app"
	}
	person := func(name string) string {
		if name == "" {
			return "someone"
		}
		return name
	}
	if s.tests == "" {
		s.tests = "[]"
	}
	if s.typescript == "" {
		s.typescript = "[]"
	}
	if s.browser == "" {
		s.browser = "[]"
	}
	ref := "refs/heads/main"
	if s.event == "pull_request" {
		ref = "refs/pull/1/merge"
	} else if s.branch != "" {
		ref = "refs/heads/" + s.branch
	}
	var run func(name string) string
	ancestors := func(name string) []string {
		var out []string
		var walk func(string)
		walk = func(n string) {
			for _, need := range needs(w.Jobs[n]) {
				out = append(out, need)
				walk(need)
			}
		}
		walk(name)
		return out
	}
	run = func(name string) string {
		if r, ok := results[name]; ok {
			return r
		}
		j := w.Jobs[name]
		vars := map[string]string{
			"github.ref": ref, "inputs.bypass": fmt.Sprint(s.bypass),
			"github.event_name": s.event, "github.repository": "acme/app", "github.actor": person(s.actor),
			"github.event.pull_request.head.repo.full_name": head, "github.event.pull_request.user.login": person(s.author),
		}
		for _, n := range needs(j) {
			vars["needs."+n+".result"] = run(n)
		}
		outputs := map[string]string{"all": `["dev"]`, "first_wave": s.first, "production": s.production, "checks": s.checks, "deploy_tests": s.tests, "browser_tests": s.browser, "typescript": s.typescript}
		for k, v := range outputs {
			if _, ok := w.Jobs["setup"].Outputs[k]; !ok || run("setup") != "success" {
				v = ""
			}
			if name != "setup" && slices.Contains(needs(j), "setup") {
				vars["needs.setup.outputs."+k] = v
			}
		}
		succeeded := true
		for _, a := range ancestors(name) {
			succeeded = succeeded && run(a) == "success"
		}
		funcs := map[string]bool{"always": true, "cancelled": s.runCancelled, "success": succeeded && !s.runCancelled}
		runs := true
		if j.If != "" {
			runs = evaluate(t, j.If, vars, funcs)
		}
		if !statusFunction.MatchString(j.If) {
			runs = runs && funcs["success"]
		}
		switch {
		case !runs:
			results[name] = "skipped"
		case s.ends[name] != "":
			results[name] = s.ends[name]
		default:
			results[name] = "success"
		}
		return results[name]
	}
	results["setup"] = "success"
	if r := s.ends["setup"]; r != "" {
		results["setup"] = r
	}
	for name := range w.Jobs {
		run(name)
	}
	return results
}

func ran(result string) bool { return result != "skipped" }

const oneCheck = `["go-test"]`

func TestNothingIsDeployedUnlessEveryJobBeforePassed(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	ends := []string{"success", "failure", "cancelled", "skipped"}
	deployed := 0
	for _, setup := range ends[:3] {
		for _, check := range ends[:3] {
			for _, build := range ends[:3] {
				for _, code := range ends { // a runner can lose a job, so any end is possible
					for _, first := range []string{`["dev"]`, "[]"} {
						for _, firstEnds := range ends[:3] {
							s := scenario{event: "push", first: first, production: `["prod"]`, checks: oneCheck,
								ends: map[string]string{"setup": setup, "check": check, "build": build, "code-checks": code, "apply": firstEnds}}
							got := play(t, w, s)
							passed := setup == "success" && check == "success" && build == "success" && code == "success"
							if want := passed && first != "[]"; ran(got["apply"]) != want {
								t.Errorf("%+v: apply is %s, want it to run: %v", s, got["apply"], want)
							}
							want := passed && (first == "[]" || firstEnds == "success")
							if ran(got["apply-production"]) != want {
								t.Errorf("%+v: apply-production is %s, want it to run: %v", s, got["apply-production"], want)
							}
							if want {
								deployed++
							}
							if got["plan"] != "skipped" || got["rdk-checks"] != "skipped" {
								t.Errorf("%+v: a push planned or made the check for pull requests: %v", s, got)
							}
						}
					}
				}
			}
		}
	}
	if deployed == 0 {
		t.Error("nothing was ever deployed; the test proves nothing")
	}
}

// A run by hand deploys main as a merge does. With the bypass failed tests don't keep production back, and all else still does.
func TestARunByHand(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	ends := []string{"success", "failure", "cancelled", "skipped"}
	for _, event := range []string{"workflow_dispatch", "push"} {
		for _, bypass := range []bool{false, true} {
			for _, failing := range []string{"", "setup", "check", "build", "code-checks", "apply", "deploy-tests", "browser-tests"} {
				for _, end := range ends[1:] {
					s := scenario{event: event, bypass: bypass, first: `["dev"]`, production: `["prod"]`, checks: oneCheck, tests: `["smoke"]`, browser: `["pages"]`, ends: map[string]string{failing: end}}
					got := play(t, w, s)
					tests := strings.HasSuffix(failing, "-tests")
					if want := failing == "" || tests && bypass && end != "skipped"; ran(got["apply-production"]) != want || ran(got["deploy-tests-production"]) != want {
						t.Errorf("%+v: %v, want production: %v", s, got, want)
					}
					if want := failing == "" || tests || failing == "apply" && end != "skipped"; ran(got["apply"]) != want {
						t.Errorf("%+v: %v, want the others: %v", s, got, want)
					}
				}
			}
			s := scenario{event: event, branch: "mine", bypass: bypass, first: `["dev"]`, production: `["prod"]`, checks: oneCheck, tests: `["smoke"]`, browser: `["pages"]`}
			for name, result := range play(t, w, s) {
				if ran(result) && (strings.HasPrefix(name, "apply") || strings.Contains(name, "-tests") || name == "plan") {
					t.Errorf("another branch: %s is %s", name, result)
				}
			}
		}
	}
	stopped := play(t, w, scenario{event: "workflow_dispatch", bypass: true, runCancelled: true, first: `["dev"]`, production: `["prod"]`, checks: oneCheck})
	if ran(stopped["apply"]) || ran(stopped["apply-production"]) {
		t.Errorf("cancelled: %v", stopped)
	}
}

// With no checks the job is skipped, as an empty matrix is an error, and everything
// that needs it still runs.
func TestARepositoryWithNoChecksStillDeploys(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	got := play(t, w, scenario{event: "push", first: `["dev"]`, production: `["prod"]`, checks: "[]"})
	if got["code-checks"] != "skipped" || got["apply"] != "success" || got["apply-production"] != "success" {
		t.Errorf("results = %v", got)
	}
	got = play(t, w, scenario{event: "push", first: `["dev"]`, production: `["prod"]`, checks: "[]", ends: map[string]string{"build": "failure"}})
	if ran(got["apply"]) || ran(got["apply-production"]) {
		t.Errorf("a failed build was deployed: %v", got)
	}
}

// Production waits for the tests of the environments before it, and each deployment's tests
// run only once it is there. Without tests nothing changes.
func TestTheTestsOfADeployment(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	ends := []string{"success", "failure", "cancelled"}
	for _, tests := range []string{"[]", `["smoke"]`} {
		for _, first := range []string{`["dev"]`, "[]"} {
			for _, production := range []string{`["prod"]`, "[]"} {
				for _, firstEnds := range ends {
					for _, testsEnd := range ends {
						for _, prodEnds := range ends {
							s := scenario{event: "push", first: first, production: production, checks: oneCheck, tests: tests,
								ends: map[string]string{"apply": firstEnds, "deploy-tests": testsEnd, "apply-production": prodEnds}}
							got := play(t, w, s)
							some, firstRuns := tests != "[]", first != "[]"
							testsRun := some && firstRuns && firstEnds == "success"
							prodRuns := production != "[]" && (!firstRuns || firstEnds == "success" && (!some || testsEnd == "success"))
							for name, want := range map[string]bool{"apply": firstRuns, "deploy-tests": testsRun,
								"apply-production": prodRuns, "deploy-tests-production": some && prodRuns && prodEnds == "success"} {
								if ran(got[name]) != want {
									t.Errorf("%+v: %s is %s, want it to run: %v", s, name, got[name], want)
								}
							}
						}
					}
				}
			}
		}
	}
	// A runner can lose a job, and a run can be cancelled.
	lost := play(t, w, scenario{event: "push", first: `["dev"]`, production: `["prod"]`, checks: oneCheck, tests: `["smoke"]`, ends: map[string]string{"deploy-tests": "skipped"}})
	stopped := play(t, w, scenario{event: "push", first: `["dev"]`, production: `["prod"]`, checks: oneCheck, tests: `["smoke"]`, runCancelled: true})
	request := play(t, w, scenario{event: "pull_request", first: `["dev"]`, production: `["prod"]`, checks: oneCheck, tests: `["smoke"]`})
	if ran(lost["apply-production"]) || ran(stopped["deploy-tests"]) || ran(stopped["deploy-tests-production"]) || ran(request["deploy-tests"]) || ran(request["deploy-tests-production"]) || request["rdk-checks"] != "success" {
		t.Errorf("lost: %v\nstopped: %v\nrequest: %v", lost, stopped, request)
	}
}

// The tests in a browser are beside the others: production waits for both, and neither waits for the
// other. Each is skipped by itself.
func TestTheTestsInABrowser(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	ends := []string{"success", "failure", "cancelled", "skipped"} // a runner can lose a job
	for _, tests := range []string{"[]", `["smoke"]`} {
		for _, browser := range []string{"[]", `["pages"]`} {
			for _, first := range []string{`["dev"]`, "[]"} {
				for _, firstEnds := range ends[:3] {
					for _, testsEnd := range ends {
						for _, browserEnds := range ends {
							for _, prodEnds := range ends[:2] {
								s := scenario{event: "push", first: first, production: `["prod"]`, checks: oneCheck, tests: tests, browser: browser,
									ends: map[string]string{"apply": firstEnds, "deploy-tests": testsEnd, "browser-tests": browserEnds, "apply-production": prodEnds}}
								got := play(t, w, s)
								deployed := first != "[]" && firstEnds == "success"
								prodRuns := first == "[]" || deployed && (tests == "[]" || testsEnd == "success") && (browser == "[]" || browserEnds == "success")
								if started := got["browser-tests"] != "skipped"; started != (deployed && browser != "[]" && browserEnds != "skipped") {
									t.Errorf("%+v: browser-tests is %s", s, got["browser-tests"])
								}
								for name, want := range map[string]bool{"apply-production": prodRuns, "browser-tests-production": browser != "[]" && prodRuns && prodEnds == "success"} {
									if ran(got[name]) != want {
										t.Errorf("%+v: %s is %s, want it to run: %v", s, name, got[name], want)
									}
								}
							}
						}
					}
				}
			}
		}
	}
	stopped := play(t, w, scenario{event: "push", first: `["dev"]`, production: `["prod"]`, checks: oneCheck, browser: `["pages"]`, runCancelled: true})
	request := play(t, w, scenario{event: "pull_request", first: `["dev"]`, production: `["prod"]`, checks: oneCheck, browser: `["pages"]`})
	if ran(stopped["browser-tests"]) || ran(stopped["browser-tests-production"]) || ran(request["browser-tests"]) || ran(request["browser-tests-production"]) || request["rdk-checks"] != "success" {
		t.Errorf("stopped: %v\nrequest: %v", stopped, request)
	}
}

// The build of the TypeScript apps is skipped when there are none, and nothing else is then. When
// there are some, no plan, deployment or merge goes past a build that did not succeed, and one
// that a runner lost is no exception.
func TestTheBuildOfTypeScript(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	for _, apps := range []string{"[]", `["web"]`} {
		for _, checks := range []string{"[]", oneCheck} {
			for _, build := range []string{"success", "failure", "cancelled"} {
				for _, end := range []string{"success", "failure", "cancelled", "skipped"} {
					ends := map[string]string{"build": build, "build-typescript": end}
					passed := build == "success" && (apps == "[]" || end == "success")
					push := scenario{event: "push", first: `["dev"]`, production: `["prod"]`, checks: checks, typescript: apps, ends: ends}
					got := play(t, w, push)
					if apps == "[]" && got["build-typescript"] != "skipped" {
						t.Errorf("%+v: it was built with no app", push)
					}
					for _, name := range []string{"apply", "apply-production"} {
						if ran(got[name]) != passed {
							t.Errorf("%+v: %s is %s, want it to run: %v", push, name, got[name], passed)
						}
					}
					request := push
					request.event = "pull_request"
					if got := play(t, w, request); ran(got["plan"]) != passed || ran(got["apply"]) || got["rdk-checks"] != "success" {
						t.Errorf("%+v: %v, want a plan: %v", request, got, passed) // rdk-checks always runs, and TestTheRequiredCheckSumsUpTheOthers says what it finds
					}
				}
			}
		}
	}
	for _, s := range []scenario{
		{event: "pull_request", checks: oneCheck, typescript: `["web"]`, fork: true},
		{event: "pull_request", checks: oneCheck, typescript: `["web"]`, actor: "dependabot[bot]"},
		{event: "pull_request", checks: oneCheck, typescript: `["web"]`, runCancelled: true},
	} {
		if got := play(t, w, s); ran(got["plan"]) || ran(got["build-typescript"]) == s.runCancelled {
			t.Errorf("%+v: %v", s, got)
		}
	}
}

func TestACancelledRunDeploysNothing(t *testing.T) {
	t.Parallel()
	got := play(t, parseWorkflow(t), scenario{event: "push", first: `["dev"]`, production: `["prod"]`, checks: oneCheck, runCancelled: true})
	if ran(got["apply"]) || ran(got["apply-production"]) {
		t.Errorf("results = %v", got)
	}
}

// The plans are for people to read, and slow, so they start whatever the code checks do.
func TestPlansDoNotWaitForTheCodeChecks(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	for _, end := range []string{"success", "failure", "cancelled"} {
		got := play(t, w, scenario{event: "pull_request", checks: oneCheck, ends: map[string]string{"code-checks": end}})
		if got["code-checks"] != end || got["plan"] != "success" || got["rdk-checks"] != "success" {
			t.Errorf("code-checks ends with %s: %v", end, got)
		}
	}
	if slices.Contains(needs(w.Jobs["plan"]), "code-checks") {
		t.Error("plan needs the code checks")
	}
}

// A fork's code is checked like any other: the job has no credentials to lose.
func TestCodeChecksRunForForks(t *testing.T) {
	t.Parallel()
	got := play(t, parseWorkflow(t), scenario{event: "pull_request", checks: oneCheck, fork: true})
	if got["code-checks"] != "success" || got["plan"] != "skipped" || got["rdk-checks"] != "success" {
		t.Errorf("results = %v", got)
	}
}

func TestTheExpressionReader(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"a.b-c": "x", "d": ""}
	funcs := map[string]bool{"always": true, "cancelled": false}
	for text, want := range map[string]bool{
		"a.b-c == 'x'":                         true,
		"a.b-c != 'x' || always()":             true,
		"!cancelled() && d == ''":              true,
		"(a.b-c == 'y' || d == '') && d != ''": false,
		"a.b-c == 'x' || always() && d != ''":  true, // && binds tighter
	} {
		if got := evaluate(t, text, vars, funcs); got != want {
			t.Errorf("%s = %v, want %v", text, got, want)
		}
	}
}
