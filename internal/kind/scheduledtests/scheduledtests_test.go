package scheduledtests

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/deploytests"
	"github.com/jarrod-lowe/rdk/internal/naming"
)

var (
	toAPI  = emit.Connected{Target: "core", Kind: "http-api", Settings: map[string]any{"calls": []any{"getMe"}}}
	logIn  = emit.Connected{Target: "people", Kind: "user-pool", Settings: map[string]any{"test_login": "tester"}}
	logIn2 = emit.Connected{Target: "people", Kind: "user-pool", Settings: map[string]any{"test_login": "other"}}
)

func health(to ...emit.Connected) map[string]any {
	return New().WithConnections(map[string]any{"name": "health", "description": "d"}, to)
}

func TestNames(t *testing.T) {
	for name, good := range map[string]bool{"health": true, "all-the-time": true, "main": false, "Health": false, "testing": false} {
		e := New().Schema().Validate(map[string]any{"name": name})
		if (e == nil) != good || e != nil && (e.Code != diag.CodeBadScheduledTestsName || !strings.Contains(e.Summary+e.Hint, "scheduled-tests")) {
			t.Errorf("%q: %+v", name, e)
		}
	}
}

func TestWhatTheModuleGets(t *testing.T) {
	want := map[string]any{"tests": "health", "description": "d", "environment": "${var.environment}", "zip_path": "${path.module}/../../.rdk/build/health.zip"}
	if got, err := New().ModuleCall(health(toAPI)); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	want["logs_in"] = true
	attrs := health(toAPI, logIn2, logIn)
	if got, err := New().ModuleCall(attrs); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("with a login: %v, %v", got, err)
	}
	if got := LoginPools([]emit.Connected{toAPI, logIn2, logIn}); !slices.Equal(got, []string{"people"}) {
		t.Errorf("%v", got)
	}
}

// pattern is what a setting of schedule_policy must match.
func pattern(t *testing.T, name string) *regexp.Regexp {
	t.Helper()
	for _, f := range New().Schema().Fields {
		for _, e := range f.Entry {
			if f.Name == "schedule_policy" && e.Name == name {
				return regexp.MustCompile(e.Pattern)
			}
		}
	}
	t.Fatalf("no setting %s", name)
	return nil
}

func TestHowOftenTestsMayRun(t *testing.T) {
	every, login := pattern(t, everyField), pattern(t, everyLoginField)
	for text, good := range map[string][2]bool{
		"5 minutes": {true, false}, "14 minutes": {true, false}, "15 minutes": {true, true}, "90 minutes": {true, true}, "1 hour": {true, true}, "23 hours": {true, true}, "9999 minutes": {true, true},
		"4 minutes": {}, "1 minute": {}, "0 minutes": {}, "05 minutes": {}, "1 hours": {}, "24 hours": {}, "2 hour": {}, "1 day": {}, "5": {}, "5 minutes ": {}, "0.5 hours": {},
	} {
		if got := [2]bool{every.MatchString(text), login.MatchString(text)}; got != good {
			t.Errorf("%q: %v, want %v", text, got, good)
		}
	}
	for text, want := range map[string]int{"5 minutes": 300, "1 hour": 3600, "23 hours": 82800} {
		if got := seconds(text); got != want {
			t.Errorf("%q is %d seconds", text, got)
		}
	}
}

// What rdk checks before, and what AWS is given, must be the same numbers.
func TestTheModuleHasTheSameNumbers(t *testing.T) {
	read := func(name string) string {
		b, err := fs.ReadFile(New().ModuleFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	vars, main := read("variables.tf"), read("main.tf")
	for _, want := range []string{
		fmt.Sprintf("every            = optional(string, %q)", defaultEvery),
		fmt.Sprintf("every_with_login = optional(string, %q)", defaultEveryLogin),
		fmt.Sprintf("failures_in_a_row = optional(number, %d)", defaultFailures),
	} {
		if !strings.Contains(vars, want) {
			t.Errorf("variables.tf has no %s", want)
		}
	}
	for _, want := range []string{
		fmt.Sprintf("timeout_seconds = var.logs_in ? %d : %d\n", timeoutLoginSeconds, timeoutSeconds),
		fmt.Sprintf("local.minutes * 60 + local.timeout_seconds + %d\n", slackSeconds),
		fmt.Sprintf("local.window_seconds <= %d\n", maxWindowSeconds),
	} {
		if !strings.Contains(main, want) {
			t.Errorf("main.tf has no %s", want)
		}
	}
	for name := range runVariables {
		if !strings.Contains(main, name) {
			t.Errorf("main.tf has no %s", name)
		}
	}
}

func TestTheNames(t *testing.T) {
	needs, err := New().NameNeeds(map[string]any{"name": "health"}, naming.Environment{Name: "dev", Type: "dev", Account: "a", Region: "ap-southeast-2"})
	if err != nil {
		t.Fatal(err)
	}
	var inputs []string
	qualified := map[string]string{}
	for _, n := range needs {
		inputs = append(inputs, n.Input)
		qualified[n.Input] = n.Qualifier
	}
	want := New().NameInputs()
	slices.Sort(want)
	slices.Sort(inputs)
	if !slices.Equal(inputs, want) {
		t.Errorf("%v, want %v", inputs, want)
	}
	// Two roles in one account need two names.
	if qualified[inputRole] == qualified[inputScheduleRole] {
		t.Error("both roles have the same name")
	}
}

// Tests connect to the same things, by the same rules, in both kinds.
func TestTheSameConnectionsAsDeployTests(t *testing.T) {
	a, b := New(), deploytests.New()
	if !reflect.DeepEqual(a.TargetKinds(), b.TargetKinds()) || a.DeliveredKey("core", "url") != b.DeliveredKey("core", "url") || len(a.Capabilities()) != len(b.Capabilities()) {
		t.Error("the two kinds differ")
	}
	if fe := a.CheckLinks([]emit.Connected{logIn}); fe == nil || fe.Code != diag.CodeConnectionNoCalls || strings.Contains(fe.Summary+fe.Hint, "deploy-tests") {
		t.Errorf("%+v", fe)
	}
}
