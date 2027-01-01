package settings

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/scheduledtests"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func tests(attrs m, logIn bool) parse.Definition {
	links := []emit.Connected{{Target: "core", Kind: "http-api", Settings: m{"calls": []any{"getMe"}}}}
	if logIn {
		links = append(links, emit.Connected{Target: "people", Kind: "user-pool", Settings: m{"test_login": "tester"}})
	}
	attrs["name"] = "health"
	return parse.Definition{Kind: scheduledtests.Name, Name: "health", File: "health.yaml", Attrs: scheduledtests.New().WithConnections(attrs, links)}
}

func testsPolicy(attrs m) parse.Definition {
	return parse.Definition{Kind: "policy/scheduled-tests", Name: "tests", File: "tests.yaml", Attrs: attrs}
}

// rdk's own value differs by the type of environment, also for an entry that leaves it out. And only one of
// the two times counts.
func TestHowOftenTestsRun(t *testing.T) {
	const every, login, failures = "schedule.every", "schedule.every_with_login", "alarm.failures_in_a_row"
	slow := testsPolicy(m{
		"schedules": m{"slow": m{"every": m{"default": "6 hours"}}, "logins": m{"every_with_login": m{"default": "2 hours", "prod": "15 minutes"}}},
		"defaults":  m{"schedule": m{"dev": "slow"}},
	})
	envs := []parse.Definition{env("dev", "dev"), env("live", "prod")}
	for name, c := range map[string]struct {
		defs                 []parse.Definition
		used, unused         string
		dev, live            any
		givenUsed, givenElse bool
	}{
		"the default policy":               {[]parse.Definition{tests(m{}, false)}, every, login, "1 hour", "5 minutes", true, false},
		"the default policy, with a login": {[]parse.Definition{tests(m{}, true)}, login, every, "1 hour", "1 hour", false, false},
		"a policy's default for one type":  {[]parse.Definition{slow, tests(m{}, false)}, every, login, "6 hours", "5 minutes", true, false},
		"an entry without the time":        {[]parse.Definition{slow, tests(m{"schedule_policy": "logins"}, false)}, every, login, "1 hour", "5 minutes", true, false},
		"an entry, with a login":           {[]parse.Definition{slow, tests(m{"schedule_policy": "logins"}, true)}, login, every, "2 hours", "15 minutes", true, false},
	} {
		table, ds := Resolve(append(c.defs, envs...))
		if len(ds) > 0 {
			t.Errorf("%s: %+v", name, ds)
			continue
		}
		got := map[string]Setting{}
		for _, s := range table.All("health") {
			got[s.Name] = s
		}
		if s := got[c.used]; s.In["dev"].Value != c.dev || s.In["live"].Value != c.live || s.given != c.givenUsed {
			t.Errorf("%s: %s is %+v", name, c.used, s)
		}
		if s := got[c.unused]; s.In["dev"].Value != nil || !strings.Contains(s.In["live"].Source.Unused, "test login") || s.given != c.givenElse {
			t.Errorf("%s: %s is %+v", name, c.unused, s)
		}
		if s := got[failures]; s.In["dev"].Value != 2 {
			t.Errorf("%s: %s is %+v", name, failures, s)
		}
	}
}

// An alarm of AWS's looks back a day at most.
func TestAnAlarmThatWouldLookBackTooFar(t *testing.T) {
	policy := func(every, login string, failures int) parse.Definition {
		return testsPolicy(m{
			"schedules": m{"s": m{"every": m{"default": every}, "every_with_login": m{"default": login}}},
			"alarms":    m{"a": m{"failures_in_a_row": m{"default": failures}}},
			"defaults":  m{"schedule": m{"default": "s"}, "alarm": m{"default": "a"}},
		})
	}
	for name, c := range map[string]struct {
		policy parse.Definition
		logIn  bool
		says   []string // none if it is fine
	}{
		"just fits":             {policy("6 hours", "1 hour", 3), false, nil},
		"a day":                 {policy("6 hours", "1 hour", 4), false, []string{"every 6 hours", "every of s in tests.yaml", "4 failures in a row", "set failures_in_a_row to 3 or less"}},
		"the other time counts": {policy("6 hours", "1 hour", 4), true, nil},
		"with a login":          {policy("5 minutes", "12 hours", 2), true, []string{"every_with_login of s", "to 1 or less"}},
		"once is enough":        {policy("23 hours", "1 hour", 1), false, nil},
	} {
		_, ds := Resolve([]parse.Definition{c.policy, tests(m{}, c.logIn), env("dev", "dev")})
		if len(c.says) == 0 {
			if len(ds) > 0 {
				t.Errorf("%s: %+v", name, ds)
			}
			continue
		}
		if len(ds) != 1 || ds[0].Code != diag.CodeScheduledTestsWindow {
			t.Errorf("%s: %+v", name, ds)
			continue
		}
		for _, s := range c.says {
			if !strings.Contains(ds[0].Summary+ds[0].Hint, s) {
				t.Errorf("%s: no %q in %+v", name, s, ds[0])
			}
		}
	}
}
