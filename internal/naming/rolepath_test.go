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

func TestPathsOverlap(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"/a/b/", "/a/b/", true}, {"/a/", "/a/b/", true}, {"/a/b/", "/a/", true},
		{"/a/b/", "/a/bc/", false}, {"/a/b/", "/a/c/", false},
	} {
		if got := PathsOverlap(c.a, c.b); got != c.want {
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
				if PathsOverlap(p, q) {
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

func TestCheckParameterPath(t *testing.T) {
	longest := "/" + strings.Repeat("a", MaxParameterPathLength-2) + "/"
	for _, p := range []string{"/acme/dev/", "/a/", "/Teams/x.y_z-w/", longest, "/x/aws/", "/my-aws/"} {
		if err := CheckParameterPath(p); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
	}
	for p, why := range map[string]string{
		"":                       "empty",
		"/":                      "every parameter",
		"acme/dev/":              "begin and end",
		"/acme/dev":              "begin and end",
		"//":                     "empty segment",
		"/acme//dev/":            "empty segment",
		"/acme/*/":               "only letters",
		"/acme/de?/":             "only letters",
		"/${aws:username}/":      "only letters",
		"/a b/":                  "only letters",
		"/a+b/":                  "only letters",
		"/a\n/":                  "only letters",
		"/aws/x/":                "AWS keeps",
		"/AWS/x/":                "AWS keeps",
		"/ssm/":                  "AWS keeps",
		"/awsome/dev/":           "AWS keeps",
		"/SSM-tools/dev/":        "AWS keeps",
		"/" + longest[1:] + "a/": "over the limit",
	} {
		if err := CheckParameterPath(p); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%q: %v, want %q", p, err, why)
		}
	}
}

func TestDefaultParameterPath(t *testing.T) {
	n := Default{}.NewNamer()
	if p, err := n.ParameterPath("acme", Environment{Name: "dev", Type: "x"}); err != nil || p != "/acme/dev/" {
		t.Errorf("%q, %v", p, err)
	}
	for _, bad := range [][2]string{{"", "dev"}, {"acme", ""}, {"a/b", "dev"}, {"acme", "*"}, {"aws", "dev"}, {"ssm", "dev"}} {
		if p, err := n.ParameterPath(bad[0], Environment{Name: bad[1]}); err == nil {
			t.Errorf("%v gives %q", bad, p)
		}
	}
}
