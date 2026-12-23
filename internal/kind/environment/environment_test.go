package environment

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func TestSchemaIsDocumented(t *testing.T) {
	s := New().Schema()
	if s.Name != "environment" || s.Description == "" {
		t.Fatalf("schema = %+v", s)
	}
	want := []string{"name", "description", "type", "account", "region", "reviewers"}
	if len(s.Fields) != len(want) {
		t.Fatalf("fields = %d, want %d", len(s.Fields), len(want))
	}
	for i, f := range s.Fields {
		// reviewers is the one optional field.
		if f.Name != want[i] || f.Required != (f.Name != "reviewers") || f.Description == "" || f.Example == "" {
			t.Errorf("field %d = %+v", i, f)
		}
	}
}

func TestReviewersAcceptUsersAndTeams(t *testing.T) {
	f, ok := New().Schema().Field("reviewers")
	if !ok || f.Type != schema.ListType || f.Item == nil {
		t.Fatalf("reviewers = %+v, want a list with an item", f)
	}
	re := regexp.MustCompile(f.Item.Pattern)
	for _, good := range []string{"alice", "Alice-B", "acme-org/platform", "acme/team_1.x"} {
		if !re.MatchString(good) {
			t.Errorf("%q rejected", good)
		}
	}
	for _, bad := range []string{"", "-alice", "alice-", "a--b", "a/b/c", "/team", "org/", "has space", "a@b"} {
		if re.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestReviewersAccessor(t *testing.T) {
	got := Reviewers(map[string]any{"reviewers": []string{"a", "o/t"}})
	if !slices.Equal(got, []string{"a", "o/t"}) {
		t.Errorf("Reviewers = %v", got)
	}
	if got := Reviewers(map[string]any{}); len(got) != 0 {
		t.Errorf("Reviewers = %v, want none", got)
	}
}

func TestFromAttrs(t *testing.T) {
	got := FromAttrs(map[string]any{"name": "stage", "type": "stage", "account": "123456789012", "region": "ap-southeast-2", "description": "x"})
	want := naming.Environment{Name: "stage", Type: "stage", Account: "123456789012", Region: "ap-southeast-2"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestReviewersLimitsAndNumbers(t *testing.T) {
	f, _ := New().Schema().Field("reviewers")
	if !f.Unique || !f.UniqueFold || f.MaxItems != 6 || !f.Item.RejectNumber {
		t.Errorf("reviewers = unique %v, max %d, rejectNumber %v; want true, 6, true", f.Unique, f.MaxItems, f.Item.RejectNumber)
	}
	if !strings.Contains(f.Description, "only on production") {
		t.Errorf("description does not say reviewers only apply to production: %q", f.Description)
	}
}
