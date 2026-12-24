package gitremote

import (
	"strings"
	"testing"
)

// Repository gives the host with the owner and name, so a caller can look for
// the deployment file at host/owner/name without assuming the host.
func TestRepositoryFromRemote(t *testing.T) {
	cases := map[string]string{
		"git@github.com:acme-org/acme.git":                     "github.com/acme-org/acme",
		"git@github.com:acme-org/acme":                         "github.com/acme-org/acme",
		"ssh://git@github.com/acme-org/acme.git":               "github.com/acme-org/acme",
		"ssh://git@github.com:22/acme-org/acme":                "github.com/acme-org/acme",
		"https://github.com/acme-org/acme.git":                 "github.com/acme-org/acme",
		"https://github.com/acme-org/acme":                     "github.com/acme-org/acme",
		"https://github.com/acme-org/acme/":                    "github.com/acme-org/acme",
		"https://user:tok3n@github.com/acme-org/acme.git":      "github.com/acme-org/acme",
		"https://tok3n@github.com/acme-org/acme":               "github.com/acme-org/acme",
		"https://GitHub.com/Acme-Org/Acme.Repo.git":            "github.com/Acme-Org/Acme.Repo",
		"https://github.com/acme-org/my.repo_1":                "github.com/acme-org/my.repo_1",
		"https://github.com/o/.github":                         "github.com/o/.github",
		"git@github.com:o/.github.git":                         "github.com/o/.github",
		"ssh://git@github.com/o/.github.git":                   "github.com/o/.github",
		"https://github.com:443/o/r.git/":                      "github.com/o/r",
		"https://github.com/o/..x":                             "github.com/o/..x",
		"https://github.com/o/.":                               "",
		"https://github.com/o/..":                              "",
		"https://github.com/o/.git":                            "",
		"https://github.com/o//r":                              "",
		"https://xgithub.com/o/r":                              "",
		"https://github.com.evil.com/o/r":                      "",
		"https://github.com@evil.com/o/r":                      "",
		"https://u:p@evil.com/github.com/r":                    "",
		"https://gitlab.com/acme-org/acme.git":                 "",
		"git@gitlab.com:acme-org/acme.git":                     "",
		"https://github.example.com/acme-org/acme":             "",
		"https://github.com/acme-org":                          "",
		"https://github.com/acme-org/acme/extra":               "",
		"https://github.com/-bad-/acme":                        "",
		"https://github.com/" + strings.Repeat("a", 40) + "/x": "",
		"file:///tmp/github.com/a/b":                           "",
		"/srv/git/acme.git":                                    "",
		"":                                                     "",
		"https://user:tok3n@github.com":                        "",
	}
	for raw, want := range cases {
		got, ok := Repository(raw)
		if got.String() != want || ok != (want != "") {
			t.Errorf("Repository(%q) = %q, %v, want %q", strings.ReplaceAll(raw, "tok3n", "<secret>"), got.String(), ok, want)
		}
	}
}

func TestRemoteHoldsHostOwnerAndName(t *testing.T) {
	r, ok := Repository("https://GitHub.com/Acme-Org/Acme.Repo.git")
	if !ok || r.Host != "github.com" || r.Owner != "Acme-Org" || r.Name != "Acme.Repo" {
		t.Fatalf("remote = %+v, %v", r, ok)
	}
	if r.OwnerName() != "Acme-Org/Acme.Repo" || r.String() != "github.com/Acme-Org/Acme.Repo" {
		t.Errorf("OwnerName %q, String %q", r.OwnerName(), r.String())
	}
}
