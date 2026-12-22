// Package version reports the rdk version, taken from Go's build info.
package version

import (
	"runtime/debug"
	"strings"

	"golang.org/x/mod/semver"
)

// Dev is the version of a build that is not an installable release: `go build`
// or `go run` in a checkout, tests, or a binary with no build info. The
// generated pipeline skips its drift check for it.
const Dev = "dev"

// Current is the version of the running rdk. It is the single accessor the rest
// of the code calls.
func Current() string {
	info, ok := debug.ReadBuildInfo()
	return From(info, ok)
}

// From reports the version recorded in info: the main module's version when it
// is one `go install …@<version>` can reproduce, otherwise Dev.
//
// Evidence (Go 1.26.1, scratch module in a git checkout):
//
//	go build, clean checkout, no tag      v0.0.0-<time>-<commit>        Sum ""
//	go build, at tag v1.2.3               v1.2.3+dirty (untracked files) Sum ""
//	go build, past tag v1.2.3             v1.2.4-0.<time>-<commit>+dirty Sum ""
//	go run / go test                      (devel)                        Sum ""
//	go install example.com/m@v1.2.3       v1.2.3                         Sum "h1:…"
//
// Since Go 1.24 a checkout build is stamped with a version derived from VCS
// state, which looks like a pseudo-version but names a tree that may not be
// published (and "+dirty" never is). What separates it from an installable
// build is the module's checksum: a downloaded module (go install m@v) has a
// Sum, a main module built from a checkout has none. So the version counts only
// when it is valid semver, has a Sum, and is not "+dirty".
func From(info *debug.BuildInfo, ok bool) string {
	if !ok || info == nil {
		return Dev
	}
	v := info.Main.Version
	if v == "" || v == "(devel)" || !semver.IsValid(v) {
		return Dev
	}
	if info.Main.Sum == "" || strings.HasSuffix(v, "+dirty") {
		return Dev
	}
	return v
}
