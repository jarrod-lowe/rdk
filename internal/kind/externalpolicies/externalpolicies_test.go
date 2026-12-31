package externalpolicies

import (
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestTheRepositoryIsOneOnGitHub(t *testing.T) {
	validate := New().Schema().Validate
	for url, good := range map[string]bool{
		"https://github.com/acme/rdk-policies": true, "https://github.com/acme/.github": true,
		"http://github.com/acme/rdk-policies": false, "github.com/acme/rdk-policies": false, "acme/rdk-policies": false,
		"https://github.com/acme": false, "https://github.com/acme/rdk-policies/": false, "https://github.com/acme/rdk-policies.git": false,
		"https://github.com/acme/rdk-policies/tree/main": false, "https://github.com/-acme/x": false, "https://github.com/acme/..": false,
		"https://me:" + "key@github.com/acme/x": false, "https://gitlab.com/acme/x": false, "https://github.com.evil.example/acme/x": false,
	} {
		fe := validate(map[string]any{"repository": url, "version": "v1.0.0"})
		if (fe == nil) != good {
			t.Errorf("%s: %+v", url, fe)
		}
		if fe != nil && (fe.Code != diag.CodeFieldBadFormat || fe.Field != "repository" || strings.Contains(fe.Summary+fe.Hint, "key")) {
			t.Errorf("%s: %+v", url, fe)
		}
	}
}

func TestTheVersionIsATag(t *testing.T) {
	f, _ := New().Schema().Field(VersionField)
	for version, good := range map[string]bool{"v1.2.0": true, "v0.0.10": true, "main": false, "1.2.0": false, "v1.2": false, "v1.02.0": false, "v1.2.0-rc1": false, "v1.2.0\n": false, "v1.2.0/../x": false} {
		if regexp.MustCompile(f.Pattern).MatchString(version) != good {
			t.Errorf("%q", version)
		}
	}
	s := FromAttrs(map[string]any{"repository": "https://github.com/acme/rdk-policies", "version": "v1.2.0"})
	if s.Archive() != "https://codeload.github.com/acme/rdk-policies/tar.gz/refs/tags/v1.2.0" || s.String() != "https://github.com/acme/rdk-policies at v1.2.0" {
		t.Errorf("%s, %s", s, s.Archive())
	}
}
