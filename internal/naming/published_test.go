package naming

import (
	"regexp"
	"strings"
	"testing"
)

func TestTheDefaultPublishedPaths(t *testing.T) {
	n := Default{}.NewNamer()
	env := Environment{Name: "test", Type: "stage", Account: "000000000000", Region: "ap-southeast-2"}
	if got, err := n.PublishedPath(env); err != nil || got != "/published/test/" {
		t.Errorf("the environment's: %q, %v", got, err)
	}
	if got, err := n.ProjectPublishedPath("jmail-core", env); err != nil || got != "/published/test/jmail-core/" {
		t.Errorf("the project's: %q, %v", got, err)
	}
	got, err := n.PublishedName("jmail-core", env, "raw-email", "url")
	if err != nil || got != "/published/test/jmail-core/raw-email/url" {
		t.Errorf("a value's: %q, %v", got, err)
	}
	if err := CheckPublishedName("/published/test/jmail-core/", got); err != nil {
		t.Errorf("the default policy breaks rdk's own check: %v", err)
	}
	for _, bad := range [][]string{{"", "api", "url"}, {"a/b", "api", "url"}, {"core", "", "url"}, {"core", "api/x", "url"}, {"core", "api", "URL"}, {"core", "api", "a--b"},
		{"core", strings.Repeat("a", 600), "url"}} {
		if got, err := n.PublishedName(bad[0], env, bad[1], bad[2]); err == nil {
			t.Errorf("%q: made %q", bad, got)
		}
	}
	for _, env := range []Environment{{}, {Name: "a/b"}} {
		if got, err := n.PublishedPath(env); err == nil {
			t.Errorf("%+v: made %q", env, got)
		}
		if got, err := n.ProjectPublishedPath("core", env); err == nil {
			t.Errorf("%+v: made %q", env, got)
		}
	}
	// A path that is too long for the roles' policies.
	if got, err := n.ProjectPublishedPath(strings.Repeat("a", 200), Environment{Name: "test"}); err == nil {
		t.Errorf("made %q", got)
	}
}

func TestCheckPublishedName(t *testing.T) {
	const path = "/published/test/core/"
	for _, good := range []string{path + "url", path + "api/url", path + "API.v1_url", path + strings.Repeat("a/", 11) + "a"} {
		if err := CheckPublishedName(path, good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	for bad, why := range map[string]string{
		path:                                  "names nothing",
		"/published/test/other/url":           "not inside",
		"/published/test/core":                "not inside",
		path + "api//url":                     "empty segment",
		path + "api/url/":                     "end with a slash",
		path + "api/*":                        "only letters",
		path + "${x}":                         "only letters",
		path + AccountPlaceholder:             "only letters",
		path + strings.Repeat("a", 600):       "over the limit",
		path + strings.Repeat("a/", 12) + "a": "levels",
	} {
		if err := CheckPublishedName(path, bad); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v, want %q", bad, err, why)
		}
	}
}

func TestIsFlat(t *testing.T) {
	pattern := regexp.MustCompile(FlatPattern)
	for _, s := range []string{"api", "raw-email", "2fa", "a1-b2"} {
		if !IsFlat(s) || !pattern.MatchString(s) {
			t.Errorf("%q is refused", s)
		}
	}
	for _, s := range []string{"", "-a", "a-", "a--b", "A", "a_b", "a/b", "é"} {
		if IsFlat(s) || pattern.MatchString(s) {
			t.Errorf("%q is taken", s)
		}
	}
}
