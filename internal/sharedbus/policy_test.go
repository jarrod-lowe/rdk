package sharedbus

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// These tests evaluate the policy as IAM's documentation says it does. Like those of internal/bootstrap this is a model: only
// a live test shows that AWS agrees.

// caller is who makes a subscriber, or changes its filter: a role's ARN, which has its path, and its tags.
type caller struct {
	arn  string
	tags map[string]string
}

const (
	account  = "arn:aws:iam::111111111111:"
	busARN   = "arn:aws:events:ap-southeast-2:111111111111:event-busv2/core-test-events/1"
	multiple = "ForAnyValue:"
)

// matches is IAM's comparison with wildcards.
func matches(pattern, s string) bool {
	return regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$").MatchString(s)
}

// denies reports whether a policy refuses a caller's subscriber with a filter for these events. Nil is for a filter with no names.
func denies(t *testing.T, policy map[string]any, who caller, names []string) bool {
	t.Helper()
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("{partition}", "aws", "{account}", "111111111111", "{bus}", busARN).Replace(string(raw))
	var doc struct {
		Version   string
		Statement []struct {
			Effect, Principal, Resource string
			Action                      []string
			Condition                   map[string]map[string]any
		}
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	denied := false
	for _, s := range doc.Statement {
		if s.Effect != "Deny" || s.Principal != "*" || s.Resource != busARN || !slices.Equal(s.Action, []string{"events:CreateSubscriber", "events:UpdateSubscriber"}) || doc.Version != "2012-10-17" {
			t.Fatalf("not a statement that the tests know: %+v", s)
		}
		holds := true // conditions hold together
		for operator, keys := range s.Condition {
			for key, v := range keys {
				var want, have []string
				switch v := v.(type) {
				case string:
					want = []string{v}
				case []any:
					if len(v) < 2 {
						t.Errorf("%s has a list of %d, which AWS would give back as one value", key, len(v))
					}
					for _, e := range v {
						want = append(want, e.(string))
					}
				}
				switch tag, isTag := strings.CutPrefix(key, "aws:PrincipalTag/"); {
				case key == "events:Metadata/event":
					have = names
				case key == "aws:PrincipalArn":
					have = []string{who.arn}
				case isTag:
					for k, value := range who.tags {
						if strings.EqualFold(k, tag) {
							have = []string{value}
						}
					}
				default:
					t.Fatalf("an unknown key %s", key)
				}
				if strings.HasPrefix(operator, multiple) != (key == "events:Metadata/event" && operator != "Null") {
					t.Errorf("%s on %s: only a key with several values takes ForAnyValue", operator, key)
				}
				switch operator {
				case "Null":
					holds = holds && (len(have) == 0) == (want[0] == "true")
				case multiple + "StringEquals":
					holds = holds && slices.ContainsFunc(have, func(h string) bool { return slices.Contains(want, h) })
				case multiple + "StringNotEquals": // one that is none of them
					holds = holds && slices.ContainsFunc(have, func(h string) bool { return !slices.Contains(want, h) })
				case "StringNotEquals": // true without the key
					holds = holds && (len(have) == 0 || !slices.Contains(want, have[0]))
				case "ArnNotLike":
					holds = holds && !slices.ContainsFunc(want, func(w string) bool { return matches(w, have[0]) })
				default:
					t.Fatalf("an unknown operator %s", operator)
				}
			}
		}
		denied = denied || holds
	}
	return denied
}

func list(values ...string) schema.ByType { return schema.ByType{"default": values} }

func rdkRole(project, environment string) caller {
	return caller{account + "role/" + project + "-" + environment + "-rdk-apply", map[string]string{"rdk:project": project, "rdk:environment": environment}}
}

const inEnvironment = "${environment}"

// theDesigns is the example in the design, with one more event that another project has.
func theDesigns() []events.Permission {
	return []events.Permission{
		{Events: []string{"action-requested"}, Roles: []events.RoleGrant{
			{Tags: map[string]schema.ByType{"rdk:project": list("jmail-email"), "rdk:environment": list(inEnvironment)}},
			{Path: list("/other-app/"), Name: list("other-app-" + inEnvironment + "-*")},
		}},
		{Entry: 1, Events: []string{"message-stored", "thread-closed"}, Roles: []events.RoleGrant{
			{Tags: map[string]schema.ByType{"rdk:project": list("reports"), "rdk:environment": {"default": []string{inEnvironment}, "prod": []string{"prod", "test"}}}},
		}},
		{Entry: 2, Events: []string{"thread-closed"}, Roles: []events.RoleGrant{{Name: list("watcher")}}},
	}
}

func TestThePolicyRefusesWhatIsNotGranted(t *testing.T) {
	policy, ok := Policy("core", "test", "stage", theDesigns())
	if !ok {
		t.Fatal("too long")
	}
	mail, reports := rdkRole("jmail-email", "test"), rdkRole("reports", "test")
	other := caller{account + "role/other-app/other-app-test-deploy", nil}
	administrator := caller{account + "role/aws-reserved/sso.amazonaws.com/ap-southeast-2/AWSReservedSSO_AWSAdministratorAccess_0123456789abcdef", nil}
	action, stored, closed := "action-requested", "message-stored", "thread-closed"
	for name, c := range map[string]struct {
		who    caller
		events []string
		denied bool
	}{
		"the bus's own project":                          {rdkRole("core", "test"), []string{action}, false},
		"its own, for an event that is not shared":       {rdkRole("core", "test"), []string{"private"}, false},
		"its own, with no names":                         {rdkRole("core", "test"), nil, false},
		"a role that fits by its tags":                   {mail, []string{action}, false},
		"one that fits by its path and name":             {other, []string{action}, false},
		"one from the wrong environment":                 {rdkRole("jmail-email", "prod"), []string{action}, true},
		"one from the wrong environment, by its name":    {caller{account + "role/other-app/other-app-prod-deploy", nil}, []string{action}, true},
		"one that fits by a path under it and its name":  {caller{account + "role/other-app/team/other-app-test-deploy", nil}, []string{action}, false},
		"the right name at a path that only begins so":   {caller{account + "role/other-app-two/other-app-test-deploy", nil}, []string{action}, true},
		"the right name at another path":                 {caller{account + "role/other-app-test-deploy", nil}, []string{action}, true},
		"the right path with another name":               {caller{account + "role/other-app/else", nil}, []string{action}, true},
		"another project":                                {rdkRole("else", "test"), []string{action}, true},
		"a role without tags":                            {caller{account + "role/someone", nil}, []string{action}, true},
		"a user":                                         {caller{account + "user/someone", nil}, []string{action}, true},
		"an event for another role":                      {mail, []string{stored}, true},
		"an event that is not shared":                    {mail, []string{"private"}, true},
		"two events, of which one is for another role":   {mail, []string{action, stored}, true},
		"two events, of which one is not shared":         {mail, []string{action, "private"}, true},
		"no names in the filter":                         {mail, nil, true},
		"no names, and nothing fits":                     {caller{account + "role/someone", nil}, nil, true},
		"another role with its own events":               {reports, []string{stored, closed}, false},
		"that role with the first one's":                 {reports, []string{action}, true},
		"a name alone, with no path":                     {caller{account + "role/watcher", nil}, []string{closed}, false},
		"a name alone, with some path":                   {caller{account + "role/a/b/watcher", nil}, []string{closed}, false},
		"a name alone, for the other event of the entry": {caller{account + "role/watcher", nil}, []string{stored}, true},
		"a name that only ends like it":                  {caller{account + "role/night-watcher", nil}, []string{closed}, true},
		"an administrator of Identity Center":            {administrator, nil, false},
		"another role of Identity Center":                {caller{strings.Replace(administrator.arn, "AWSAdministratorAccess", "ReadOnly", 1), nil}, nil, true},
		"a role that only has an administrator's name":   {caller{account + "role/AWSReservedSSO_AWSAdministratorAccess_0123456789abcdef", nil}, nil, true},
	} {
		if got := denies(t, policy, c.who, c.events); got != c.denied {
			t.Errorf("%s: denied is %v", name, got)
		}
	}
}

// What a type of environment has of its own holds there only.
func TestThePolicyOfEachTypeOfEnvironment(t *testing.T) {
	policy, _ := Policy("core", "prod", "prod", theDesigns())
	for _, env := range []string{"prod", "test", "dev"} {
		if got := denies(t, policy, rdkRole("reports", env), []string{"message-stored"}); got != (env == "dev") {
			t.Errorf("reports of %s at prod's bus: denied is %v", env, got)
		}
	}
	if !denies(t, policy, rdkRole("jmail-email", "test"), []string{"action-requested"}) {
		t.Error("prod's bus lets in a role of test")
	}
}

// AWS refuses a policy where a Deny tests the names of the filter's events, and no other Deny refuses a filter without names to
// exactly the same callers (seen in AWS).
func TestEachDenyOfNamesHasOneForNoNames(t *testing.T) {
	policy, _ := Policy("core", "test", "stage", theDesigns())
	who := func(c map[string]map[string]any) string {
		out := map[string]map[string]any{}
		for operator, keys := range c {
			if _, names := keys[eventKey]; !names {
				out[operator] = keys
			}
		}
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	noNames := map[string]int{}
	statements := policy["Statement"].([]map[string]any)
	sids := map[any]bool{}
	for _, s := range statements {
		sids[s["Sid"]] = true
		if c := s["Condition"].(map[string]map[string]any); c["Null"] != nil {
			noNames[who(c)]++
		}
	}
	if len(sids) != len(statements) {
		t.Error("two statements have the same Sid")
	}
	for _, s := range statements {
		if n := noNames[who(s["Condition"].(map[string]map[string]any))]; n != 1 {
			t.Errorf("%s has %d statements that refuse a filter without names to the same callers", s["Sid"], n)
		}
	}
}

// Each role can fail to fit in several ways, so this grows. All of them have to be there, and no more.
func TestEveryCombinationOfThreeRoles(t *testing.T) {
	tags := func(a, b string) events.RoleGrant {
		return events.RoleGrant{Tags: map[string]schema.ByType{"a": list(a), "b": list(b)}}
	}
	policy, _ := Policy("core", "test", "stage", []events.Permission{{Events: []string{"e"}, Roles: []events.RoleGrant{tags("1", "1"), tags("2", "2"), tags("1", "3")}}})
	for _, a := range []string{"1", "2", "3"} {
		for _, b := range []string{"1", "2", "3"} {
			fits := a == "1" && b != "2" || a == "2" && b == "2"
			if got := denies(t, policy, caller{account + "role/x", map[string]string{"A": a, "b": b}}, []string{"e"}); got == fits {
				t.Errorf("a=%s b=%s: denied is %v", a, b, got)
			}
		}
	}
	if !denies(t, policy, caller{account + "role/x", map[string]string{"a": "1"}}, []string{"e"}) {
		t.Error("a role without one of the tags fits")
	}
}

func TestAPolicyThatIsFarTooLong(t *testing.T) {
	var roles []events.RoleGrant
	for i := range 20 {
		v := strings.Repeat("x", i+1)
		roles = append(roles, events.RoleGrant{Tags: map[string]schema.ByType{"a": list(v), "b": list(v), "c": list(v)}})
	}
	if _, ok := Policy("core", "test", "stage", []events.Permission{{Events: []string{"e"}, Roles: roles}}); ok {
		t.Error("it is not refused")
	}
}
