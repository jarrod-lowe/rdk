package naming

import (
	"strings"
	"testing"
)

func TestCheckRolePath(t *testing.T) {
	longest := "/" + strings.Repeat("a", MaxRolePathLength-2) + "/"
	for _, p := range []string{"/rdk/acme/dev/", "/a/", "/Teams/blue+green=x,y.z@w_v-u/", longest, "/x/aws-reserved/"} {
		if err := CheckRolePath(p); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
	}
	for p, why := range map[string]string{
		"":                       "empty",
		"/":                      "every role",
		"rdk/acme/":              "begin and end",
		"/rdk/acme":              "begin and end",
		"//":                     "empty segment",
		"/rdk//dev/":             "empty segment",
		"/rdk/*/":                "only letters",
		"/rdk/de?/":              "only letters",
		"/${aws:username}/":      "only letters",
		"/{account}/":            "only letters",
		"/a b/":                  "only letters",
		"/a\"b/":                 "only letters",
		"/caf\u00e9/":            "only letters",
		"/a\n/":                  "only letters",
		"/aws-service-role/x/":   "AWS keeps",
		"/aws-reserved/x/":       "AWS keeps",
		longest[:1] + longest:    "over the limit",
		"/" + longest[1:] + "a/": "over the limit",
	} {
		if err := CheckRolePath(p); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%q: %v, want %q", p, err, why)
		}
	}
}

func TestRolePathsOverlap(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"/a/b/", "/a/b/", true}, {"/a/", "/a/b/", true}, {"/a/b/", "/a/", true},
		{"/a/b/", "/a/bc/", false}, {"/a/b/", "/a/c/", false},
	} {
		if got := RolePathsOverlap(c.a, c.b); got != c.want {
			t.Errorf("%s and %s: %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// Names joined with dashes overlap (acme with dev-x, acme-dev with x); paths do not.
func TestDefaultRolePathsNeverOverlap(t *testing.T) {
	n := Default{}.NewNamer()
	seen := map[string]string{}
	for _, project := range []string{"acme", "acme-dev", "dev", "rdk"} {
		for _, env := range []string{"dev", "dev-x", "x", "acme", "rdk"} {
			p, err := n.RolePath(project, Environment{Name: env})
			if err != nil {
				t.Fatal(err)
			}
			if want := "/rdk/" + project + "/" + env + "/"; p != want {
				t.Errorf("path = %q, want %q", p, want)
			}
			if err := CheckRolePath(p); err != nil {
				t.Error(err)
			}
			for q, who := range seen {
				if RolePathsOverlap(p, q) {
					t.Errorf("%s/%s and %s: %s and %s overlap", project, env, who, p, q)
				}
			}
			seen[p] = project + "/" + env
		}
	}
	for _, bad := range [][2]string{{"", "dev"}, {"acme", ""}, {"a/b", "dev"}, {"acme", "*"}} {
		if p, err := n.RolePath(bad[0], Environment{Name: bad[1]}); err == nil {
			t.Errorf("%v gives %q", bad, p)
		}
	}
}
