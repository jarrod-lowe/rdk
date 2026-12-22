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

	"github.com/jarrod-lowe/rdk/internal/kind/config"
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

// Repository derives a GitHub owner/name from a git remote URL, in
// any form git accepts for GitHub (scp-like, ssh://, https://, with or without
// .git, credentials, a port or a trailing slash). It parses the host and path
// itself rather than through module-path validity, which refuses perfectly good
// GitHub names such as .github, and requires the host to be exactly github.com
// and the owner/name to pass the config's own repository rule, so init never
// seeds a value apply would reject. Nothing but the validated owner/name ever
// leaves it: the URL, which may carry credentials, is not echoed. Anything else
// (another host, a GitHub Enterprise host, a local path) is not an error, just
// no repository.
func Repository(raw string) (string, bool) {
	var host, path string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", false
		}
		switch u.Scheme {
		case "http", "https", "ssh", "git":
		default:
			return "", false
		}
		host, path = u.Hostname(), u.Path
	} else if m := scpRE.FindStringSubmatch(raw); m != nil {
		host, path = m[1], m[2]
	} else {
		return "", false
	}
	if !strings.EqualFold(host, "github.com") {
		return "", false
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if !config.ValidRepository(path) {
		return "", false
	}
	return path, true
}
