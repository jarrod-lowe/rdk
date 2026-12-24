// Package gitremote reads the origin remote of a git repository and derives a
// GitHub repository from it. A remote URL may carry credentials, so callers get
// back only what was derived and validated, never the URL itself.
package gitremote

import (
	"bytes"
	"net/url"
	"os/exec"
	"regexp"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/ghrepo"
)

// OriginURL is git's answer for the origin remote's URL. A repository with no
// origin is the ordinary case, not an error. The URL may carry credentials, so
// callers must derive from it and never print it.
func OriginURL(dir string) (string, bool) {
	cmd := exec.Command("git", "remote", "get-url", "origin")
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return strings.TrimSuffix(out.String(), "\n"), true
}

var scpRE = regexp.MustCompile(`^(?:[^@/:]+@)?([^@/:]+):(.+)$`)

// Remote is the repository a git remote names: its host (lowercase, as hosts
// are), owner and name in the platform's own capitalisation. The path of a
// deployment file is its String, and the deployment's repository is OwnerName.
type Remote struct {
	Host, Owner, Name string
}

// String is host/owner/name, the path of the repository's deployment file under
// rdk/deployments (less its extension).
func (r Remote) String() string {
	if r == (Remote{}) {
		return ""
	}
	return r.Host + "/" + r.Owner + "/" + r.Name
}

// OwnerName is owner/name.
func (r Remote) OwnerName() string {
	if r == (Remote{}) {
		return ""
	}
	return r.Owner + "/" + r.Name
}

// Repository derives the host, owner and name from a git remote URL, in any
// form git accepts for GitHub (scp-like, ssh://, https://, with or without
// .git, credentials, a port or a trailing slash). It parses the host and path
// itself rather than through module-path validity, which refuses perfectly good
// GitHub names such as .github, and requires the host to be exactly github.com
// (the only host rdk supports so far) and the owner/name to pass the
// repository rule, so nothing it returns is a value apply would reject. Nothing
// but the validated host, owner and name ever leaves it: the URL, which may
// carry credentials, is not echoed. Anything else (another host, a GitHub
// Enterprise host, a local path) is not an error, just no repository.
func Repository(raw string) (Remote, bool) {
	var host, path string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return Remote{}, false
		}
		switch u.Scheme {
		case "http", "https", "ssh", "git":
		default:
			return Remote{}, false
		}
		host, path = u.Hostname(), u.Path
	} else if m := scpRE.FindStringSubmatch(raw); m != nil {
		host, path = m[1], m[2]
	} else {
		return Remote{}, false
	}
	if !strings.EqualFold(host, "github.com") {
		return Remote{}, false
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if !ghrepo.ValidRepository(path) {
		return Remote{}, false
	}
	owner, name, _ := strings.Cut(path, "/")
	return Remote{Host: "github.com", Owner: owner, Name: name}, true
}
