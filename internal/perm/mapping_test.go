package perm

import (
	"slices"
	"strings"
	"testing"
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
	// A reason lifts the tags, and not this.
	a := buildAccess(t, access(t, "feed", allow("lambda:CreateEventSourceMapping", "\"*\"", strings.TrimPrefix(why, "\n"))))
	if got := denials(t, a.Statements()); !slices.Equal(got, ownFunctionsOnly(create)) {
		t.Errorf("access without the tags gets %v", got)
	}
	// Two that ask get one of each.
	if got := denials(t, build(t, mapping, "Effect: Allow\nAction: \"lambda:*\"\nResource: \"*\"").Statements()); !slices.Equal(got, both) {
		t.Errorf("two statements get %v", got)
	}
}
