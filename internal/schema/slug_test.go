package schema

import (
	"regexp"
	"strings"
	"testing"
)

func TestResourceSlug(t *testing.T) {
	valid := regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"rdk", 20, "rdk"},
		{"my-service", 20, "my-service"},
		{"My Repo", 20, "my-repo"},
		{"Acme, Inc.", 20, "acme-inc"},
		{"123abc", 20, "project-123abc"},
		{"  --x--  ", 20, "x"},
		{"A__B..C", 20, "a-b-c"},
		{"日本語", 20, "project"},
		{"", 20, "project"},
		{"-9", 20, "project-9"},
		// Accented Latin letters are transliterated, precomposed or combining.
		{"café", 20, "cafe"},
		{"cafe\u0301", 20, "cafe"},
		{"Ünïcödé", 20, "unicode"},
		{"Straße", 20, "strasse"},
		{"Ærøskøbing", 20, "aeroskobing"},
		{"Łódź", 20, "lodz"},
		{"Đorđe þórr ð", 20, "dorde-thorr-d"},
		{"Œuvre", 20, "oeuvre"},
		// Truncation, then any dash it leaves at the end is stripped.
		{strings.Repeat("a", 25), 20, strings.Repeat("a", 20)},
		{strings.Repeat("a", 19) + "-bcd", 20, strings.Repeat("a", 19)},
		{strings.Repeat("a", 18) + "-b-cd", 20, strings.Repeat("a", 18) + "-b"},
		{"1" + strings.Repeat("a", 30), 20, "project-1" + strings.Repeat("a", 11)},
		{strings.Repeat("a", 25), 0, strings.Repeat("a", 25)},
	}
	for _, c := range cases {
		got := ResourceSlug(c.in, c.max)
		if got != c.want {
			t.Errorf("ResourceSlug(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
		if !valid.MatchString(got) || (c.max > 0 && len(got) > c.max) {
			t.Errorf("ResourceSlug(%q, %d) = %q is not a valid name within the cap", c.in, c.max, got)
		}
	}
}
