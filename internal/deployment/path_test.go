package deployment

import (
	"errors"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func diagOf(t *testing.T, err error) *diag.Error {
	t.Helper()
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	return d
}

func TestParsePathAcceptsTheShape(t *testing.T) {
	long := strings.Repeat("a", 39)
	cases := []struct {
		rel  string
		want Path
	}{
		{"github.com/acme/app.yaml", Path{"github.com", "acme", "app"}},
		{"github.com/Acme-Org/My.Repo_1.yaml", Path{"github.com", "Acme-Org", "My.Repo_1"}},
		{"github.com/a/b.yaml", Path{"github.com", "a", "b"}},
		{"github.com/" + long + "/x.yaml", Path{"github.com", long, "x"}},
		{"github.com/o/.github.yaml", Path{"github.com", "o", ".github"}},
		{"github.com/o/app.yaml.yaml", Path{"github.com", "o", "app.yaml"}},
	}
	for _, c := range cases {
		got, err := ParsePath(c.rel)
		if err != nil {
			t.Errorf("%q rejected: %v", c.rel, err)
			continue
		}
		if got != c.want {
			t.Errorf("%q = %+v, want %+v", c.rel, got, c.want)
		}
	}
}

func TestPathStringsAndRel(t *testing.T) {
	p := Path{"github.com", "Acme-Org", "acme"}
	if got := p.String(); got != "github.com/Acme-Org/acme" {
		t.Errorf("String = %q", got)
	}
	if got := p.Rel(); got != "github.com/Acme-Org/acme.yaml" {
		t.Errorf("Rel = %q", got)
	}
}

func TestParsePathRejectsWithTheRightCode(t *testing.T) {
	long := strings.Repeat("a", 40)
	cases := []struct{ rel, code string }{
		// Shape.
		{"app.yaml", diag.CodeDeploymentPathBad},
		{"README.md", diag.CodeDeploymentPathBad},
		{"github.com", diag.CodeDeploymentPathBad},
		{"github.com/acme.yaml", diag.CodeDeploymentPathBad},
		{"github.com/acme/app.yml", diag.CodeDeploymentPathBad},
		{"github.com/acme/app", diag.CodeDeploymentPathBad},
		{"github.com/acme/app.yaml.disabled", diag.CodeDeploymentPathBad},
		{"github.com/acme/sub/app.yaml", diag.CodeDeploymentPathBad},
		{"github.com//app.yaml", diag.CodeDeploymentPathBad},
		{"github.com/acme/.yaml", diag.CodeDeploymentPathBad},
		{"", diag.CodeDeploymentPathBad},
		// Host: lowercase DNS labels, no port, no scheme.
		{"GitHub.com/acme/app.yaml", diag.CodeDeploymentPathBad},
		{"github.com:443/acme/app.yaml", diag.CodeDeploymentPathBad},
		{"https:/github.com/acme/app.yaml", diag.CodeDeploymentPathBad},
		{"-github.com/acme/app.yaml", diag.CodeDeploymentPathBad},
		{"github..com/acme/app.yaml", diag.CodeDeploymentPathBad},
		{"git_hub.com/acme/app.yaml", diag.CodeDeploymentPathBad},
		// Owner and name, by GitHub's rules (ghrepo's repository rule).
		{"github.com/-a/b.yaml", diag.CodeDeploymentPathBad},
		{"github.com/a-/b.yaml", diag.CodeDeploymentPathBad},
		{"github.com/a--b/n.yaml", diag.CodeDeploymentPathBad},
		{"github.com/a_b/n.yaml", diag.CodeDeploymentPathBad},
		{"github.com/" + long + "/x.yaml", diag.CodeDeploymentPathBad},
		{"github.com/o/..yaml", diag.CodeDeploymentPathBad},
		{"github.com/o/has space.yaml", diag.CodeDeploymentPathBad},
		{"github.com/o/n@x.yaml", diag.CodeDeploymentPathBad},
		{"github.com/o/" + strings.Repeat("n", 101) + ".yaml", diag.CodeDeploymentPathBad},
		// A host that is well formed but not supported yet.
		{"github.example.com/acme/app.yaml", diag.CodeDeploymentHostUnsupported},
		{"gitlab.com/acme/app.yaml", diag.CodeDeploymentHostUnsupported},
	}
	for _, c := range cases {
		_, err := ParsePath(c.rel)
		if err == nil {
			t.Errorf("%q accepted", c.rel)
			continue
		}
		if d := diagOf(t, err); d.Code != c.code {
			t.Errorf("%q: code = %q, want %q (%s)", c.rel, d.Code, c.code, d.Summary)
		}
	}
}

func TestPathDiagnosticsNameTheExpectedShape(t *testing.T) {
	_, err := ParsePath("github.com/acme/sub/app.yaml")
	d := diagOf(t, err)
	for _, want := range []string{"github.com/acme/sub/app.yaml", "<host>/<owner>/<repo>.yaml"} {
		if !strings.Contains(d.Summary+" "+d.Hint, want) {
			t.Errorf("diagnostic %q / %q does not mention %q", d.Summary, d.Hint, want)
		}
	}
	_, err = ParsePath("gitlab.com/acme/app.yaml")
	d = diagOf(t, err)
	if !strings.Contains(d.Summary, "gitlab.com") || !strings.Contains(d.Hint, "github.com") {
		t.Errorf("host diagnostic: %q / %q", d.Summary, d.Hint)
	}
}
