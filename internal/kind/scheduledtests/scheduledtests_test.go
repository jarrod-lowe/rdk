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
	"github.com/jarrod-lowe/rdk/internal/offer"
)

var (
	toAPI  = emit.Connected{Target: "core", Kind: "http-api", Settings: map[string]any{"calls": []any{"getMe"}}}
	toSite = emit.Connected{Target: "site", Kind: "cdn"}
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
	// Only what calls an API of the project is for new versions too: no function of ours is behind a site or another's API.
	elsewhere := health(toSite, emit.Connected{Target: "shop", Kind: "external-api", Settings: map[string]any{"calls": []any{"getMe"}}})
	if got, err := New().ModuleCall(elsewhere); err != nil || !reflect.DeepEqual(got, want) || New().TestsNewVersions(elsewhere) {
		t.Errorf("with no API of the project: %v, %v", got, err)
	}
	if !New().TestsNewVersions(health(toAPI)) {
		t.Error("nothing tests new versions")
	}
	want["canary_apis"] = map[string]any{"RDK_API_CORE_URL": map[string]any{"execution_arn": "${module.core.execution_arn}", "url": "${module.core.canary_url}"}}
	want["repository"] = "${var.deployment.repository}"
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
	// Each role in one account needs its own name.
	roles := map[string]bool{}
	for _, in := range []string{inputRole, inputScheduleRole, inputCanaryRole, inputCanaryStarter} {
		roles[qualified[in]] = true
	}
	if len(roles) != 4 || qualified[inputCanary] == "" || qualified[inputCanaryLogs] == "" {
		t.Errorf("two have the same name: %v", qualified)
	}
}

// Tests connect to the same things, by the same rules, in both kinds, but for a site.
func TestTheConnectionsOfDeployTestsAndASite(t *testing.T) {
	a, b := New(), deploytests.New()
	if got := a.TargetKinds(); !slices.Equal(got, append([]string{"cdn"}, b.TargetKinds()...)) {
		t.Errorf("connects to %v", got)
	}
	if got := a.Capabilities(); !slices.Equal(got, append(b.Capabilities(), offer.VisitsSite)) {
		t.Errorf("can receive %v", got)
	}
	if got := a.DeliveredKey("core", "url"); got != b.DeliveredKey("core", "url") {
		t.Errorf("an API's address is in %s", got)
	}
	if got := a.DeliveredKey("web-app", "site_url"); got != "RDK_SITE_WEB_APP_URL" {
		t.Errorf("a site's address is in %s", got)
	}
}

func TestWhatThereIsToTest(t *testing.T) {
	a := New()
	for name, tt := range map[string]struct {
		to   []emit.Connected
		says string // "" if it is fine
	}{
		"a site":             {[]emit.Connected{toSite}, ""},
		"a login":            {[]emit.Connected{logIn}, "nothing to test"},
		"a login and a site": {[]emit.Connected{logIn, toSite}, "remove"},
	} {
		fe := a.CheckLinks(tt.to)
		if (fe == nil) != (tt.says == "") || fe != nil && (fe.Code != diag.CodeConnectionNoCalls || !strings.Contains(fe.Summary+fe.Hint, tt.says) || strings.Contains(fe.Summary+fe.Hint, "deploy-tests")) {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	// A visit is free, so it changes nothing of how often the tests run.
	if got, err := a.ModuleCall(health(toSite)); err != nil || got["logs_in"] != nil {
		t.Errorf("%v, %v", got, err)
	}
}
