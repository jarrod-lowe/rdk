package perm

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// The module that feeds a function, as in the design's example C.
const mapping = "Effect: Allow\nAction: [\"lambda:*EventSourceMapping\", \"lambda:TagResource\", \"lambda:UntagResource\"]\nResource: \"*\""

// ownFunctionsOnly is the denial for these actions, as IAM's JSON.
func ownFunctionsOnly(actions string) []string {
	return []string{`{"Sid":"OwnFunctionsOnly","Effect":"Deny","Action":` + actions + `,"Resource":"*","Condition":{"ArnNotLike":{"lambda:FunctionArn":"arn:aws:lambda:ap-southeast-2:111122223333:function:acme-dev-*"}}}`}
}

// denials is the policy's denials about mappings, as IAM gets them.
func denials(t *testing.T, out []Out) []string {
	t.Helper()
	var texts []string
	for _, o := range out {
		if !strings.Contains(strings.Join(o.Actions, " "), "EventSourceMapping") || !o.Deny {
			continue
		}
		if o.Grant != nil || o.Why == "" {
			t.Errorf("%s is not shown as rdk's own", o.Sid)
		}
		b, err := o.JSON(acme.Fill)
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, string(b))
	}
	return texts
}

// The project's tags hold what Lambda has tags for, so with them it may be asked for.
// Without them, changing a function is running code as its role.
func TestLambdaNeedsTheTags(t *testing.T) {
	for _, a := range []string{"*", "*EventSourceMapping", "CreateEventSourceMapping", "UpdateFunctionCode", "CreateCodeSigningConfig", "TagResource"} {
		text := "Effect: Allow\nAction: \"LAMBDA:" + a + "\"\nResource: \"*\""
		if g := build(t, text).Grants[0]; !g.Reaches() || g.Statement.Untagged {
			t.Errorf("%s: %+v", a, g)
		}
		_, problems := parse(t, item(text+why))
		if errs, _ := split(problems); !slices.Contains(errs, diag.CodePermissionRefused) {
			t.Errorf("lambda:%s is allowed without the tags", a)
		}
	}
	_, problems := parse(t, item("Effect: Allow\nAction: \"lambda:GetFunction\"\nResource: \"arn:aws:lambda:${region}:${account}:function:${prefix}-x\""+why))
	if len(problems) == 0 || !strings.Contains(problems[0].Hint, "remove without_tags") {
		t.Errorf("no advice: %+v", problems)
	}
	if slices.Contains(Refused(), "lambda:*") {
		t.Error("the pipeline would say that lambda cannot be asked for")
	}
}

// IAM checks a mapping's tags, and not those of the function that it calls.
func TestAMappingIsOnlyToOurOwnFunctions(t *testing.T) {
	create, change := `"lambda:CreateEventSourceMapping"`, `"lambda:UpdateEventSourceMapping"`
	both := ownFunctionsOnly("[" + create + "," + change + "]")
	for action, want := range map[string][]string{
		"lambda:*":                        both,
		"lambda:*EventSourceMapping":      both,
		"lambda:??????eventsourcemapping": both,
		"lambda:Create*":                  ownFunctionsOnly(create),
		"lambda:createeventsourcemapping": ownFunctionsOnly(create),
		"lambda:UpdateEventSourceMapping": ownFunctionsOnly(change),
		"lambda:Up*":                      ownFunctionsOnly(change),
		"lambda:DeleteEventSourceMapping": nil,
		"lambda:TagResource":              nil,
		"sqs:*":                           nil,
	} {
		text := "Effect: Allow\nAction: \"" + action + "\"\nResource: \"*\""
		if got := denials(t, build(t, text).Statements()); !slices.Equal(got, want) {
			t.Errorf("%s in permissions gets\n%s", action, strings.Join(got, "\n"))
		}
		a := buildAccess(t, access(t, "feed", allow("\""+action+"\"", "\"*\"")))
		if got := denials(t, a.Statements()); !slices.Equal(got, want) {
			t.Errorf("%s in access gets\n%s", action, strings.Join(got, "\n"))
		}
		if len(a.IDs()) != 1 {
			t.Errorf("%s: the denials are in the ids: %v", action, a.IDs())
		}
	}
	// A reason lifts the tags from access, and not this.
	a := buildAccess(t, access(t, "feed", allow("lambda:CreateEventSourceMapping", "\"*\"", strings.TrimPrefix(why, "\n"))))
	if got := denials(t, a.Statements()); !slices.Equal(got, ownFunctionsOnly(create)) {
		t.Errorf("access without the tags gets %v", got)
	}
	// Two that ask get one of each.
	if got := denials(t, build(t, mapping, "Effect: Allow\nAction: \"lambda:*\"\nResource: \"*\"").Statements()); !slices.Equal(got, both) {
		t.Errorf("two statements get %v", got)
	}
}

// The approver of a mapping reads what holds it, and of every action, what the tags allow.
func TestWhatTheApproverReadsOfLambda(t *testing.T) {
	const held = "changes which function is called, and with what: the function must have this environment's names"
	for action, want := range map[string][]string{
		"lambda:CreateEventSourceMapping": {held},
		"lambda:*EventSourceMapping":      {"includes CreateEventSourceMapping and UpdateEventSourceMapping: " + held},
	} {
		if got := buildAccess(t, access(t, "x", allow("\""+action+"\"", `"*"`))).Grants[0].Statement.Words(); !slices.Equal(got, want) {
			t.Errorf("%s in access:\n%q", action, got)
		}
	}
	const free = "can make functions with any name that is free, and give them a public address: they have this project's tags, and not its names"
	const some = "can make functions with any name that is free: they have this project's tags, and not its names"
	const byName = `"arn:aws:lambda:${region}:${account}:function:${prefix}-*"`
	for text, want := range map[string][]string{
		"Action: \"lambda:*\"\nResource: \"*\"":                                         {free},
		"Action: \"lambda:CreateFunction\"\nResource: \"*\"":                            {some},
		"Action: \"lambda:*\"\nResource: \"arn:aws:lambda:*:*:function:x*\"":            {free},
		"Action: \"lambda:*\"\nResource: " + byName:                                     nil,
		"Action: \"lambda:*\"\nResource: \"arn:aws:lambda:*:*:event-source-mapping:*\"": nil,
		"Action: \"lambda:*EventSourceMapping\"\nResource: \"*\"":                       nil,
	} {
		if got := build(t, "Effect: Allow\n"+text).Grants[0].Statement.Widens(); !slices.Equal(got, want) {
			t.Errorf("%s:\n%q", text, got)
		}
	}
}

// A micro VM runs code with a role, and rdk makes none.
func TestAModuleCannotEnterAMicroVM(t *testing.T) {
	for _, a := range []string{"RunMicrovm", "ResumeMicrovm", "ConnectMicrovm", "CreateMicrovmAuthToken", "CreateMicrovmShellAuthToken"} {
		_, problems := parse(t, item("Effect: Allow\nAction: \"lambda:"+a+"\"\nResource: \"*\""))
		if errs, _ := split(problems); !slices.Contains(errs, diag.CodePermissionRefused) {
			t.Errorf("lambda:%s is allowed", a)
		}
	}
	// What the role does to the project's own functions already is not denied.
	for _, o := range build(t, "Effect: Allow\nAction: \"lambda:*\"\nResource: \"*\"").Statements() {
		if o.Sid == "NoCode" && slices.ContainsFunc(o.Actions, func(a string) bool { return strings.Contains(a, "Function") }) {
			t.Errorf("NoCode has %v", o.Actions)
		}
	}
}
