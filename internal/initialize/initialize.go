// Package initialize implements rdk init: ensure a git repo exists, seed the
// definitions directory through repofs (Seed is create-once and symlink-safe).
package initialize

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"golang.org/x/mod/module"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// seedConfig is the user-owned config seeded on first init. It lives on disk
// under seed/ so it reads as the YAML it is: editable, lintable, diffable.

//go:embed seed/config.yaml
var seedConfig string

// repoToplevel runs `git rev-parse --show-toplevel` and hands back the
// parsed path from stdout plus git's stderr, kept separate. isRepoRoot only
// ever needs the bool, but the caller that must explain a directory git
// still can't use after `git init` needs git's own words: git names the
// actionable fix (e.g. the safe.directory command to run) on stderr, and a
// bare bool would throw that away. The streams cannot be merged before
// parsing: git writes to stderr even on success — GIT_TRACE=1,
// GIT_CURL_VERBOSE, GIT_TRACE_SETUP, and advice/hint lines all land there —
// so folding it into the same string as stdout corrupts the path with
// trace/advice text that happens to precede it. top is therefore parsed from
// stdout alone; stderr is returned only for a human-facing message.
func repoToplevel(dir string) (top string, stderr []byte, err error) {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = dir
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	err = cmd.Run()
	if err != nil {
		return "", stderrBuf.Bytes(), err
	}
	// TrimSpace would eat a real trailing/leading space in the directory
	// name — git preserves it faithfully, on Unix a path may legitimately
	// start or end with one, and isRepoRoot's comparison against dir would
	// then fail for a healthy repository. git's plumbing output always
	// terminates the line with a single "\n" (never "\r\n", even on
	// Windows: that CRLF conversion applies to checked-out file content,
	// not to command output), so only that trailing "\n" is git's framing;
	// everything else is the path.
	return strings.TrimSuffix(stdoutBuf.String(), "\n"), stderrBuf.Bytes(), nil
}

// isRepoRoot asks git whether dir is itself the root of a working
// repository, rather than inspecting the .git path directly: a worktree's
// .git is a file, not a directory, and one that is malformed or unreadable
// is indistinguishable from a healthy one by stat alone. git is the
// authority on what git can use. Comparing the toplevel keeps the existing
// behaviour that a subdirectory of a repo still gets its own.
func isRepoRoot(dir string) bool {
	top, _, err := repoToplevel(dir)
	if err != nil {
		return false
	}
	topReal, err := filepath.EvalSymlinks(top)
	if err != nil {
		return false
	}
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	return topReal == want
}

// Options carries the flags of rdk init.
type Options struct {
	// Module is the Go module path from --module. ModuleGiven distinguishes
	// an absent flag from an explicitly empty one (--module ""), which is a
	// mistake to report, not a request for the default.
	Module      string
	ModuleGiven bool
	// GoVersion is the toolchain version the go.mod seed records, in
	// runtime.Version() form. Injected so tests don't depend on the toolchain
	// they happen to run under; empty means rdk's own.
	GoVersion string
}

// Result is what init has to tell the user beyond success. It is returned
// rather than logged here because this package has no logger: the cmd layer
// owns output.
type Result struct {
	// ModuleIgnored is set when --module was given but go.mod already exists,
	// so the flag had no effect. Informational, not an error.
	ModuleIgnored bool
	// GoModSeeded is set when this run created go.mod.
	GoModSeeded bool
	// ProjectName is the name seeded into rdk/config.yaml, a slug of the
	// directory's name (empty if the config already existed). ProjectNameDiffers
	// is set when that is not the directory's name, so the caller can say so.
	ProjectName        string
	ProjectNameDiffers bool
	// Repository is the GitHub owner/name seeded into rdk/config.yaml, taken
	// from the origin remote; empty when none was (or the config existed).
	Repository string
	// Warnings are things the user should hear about that did not stop init.
	Warnings []diag.Diagnostic
}

// Run initialises dir as an rdk repository. The store must be rooted at dir.
func Run(store repofs.Store, dir string, opts Options) (Result, error) {
	var res Result
	// Validated before anything is touched: a bad flag should not leave a
	// half-initialised repository behind.
	if opts.ModuleGiven {
		if err := module.CheckPath(opts.Module); err != nil {
			return res, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodeInvalidFlag,
				Summary: "rdk init: --module is not a valid Go module path",
				Hint:    "give a path such as github.com/acme/svc",
			})
		}
	}
	if !isRepoRoot(dir) {
		cmd := exec.Command("git", "init")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			// Git's own output is the cause, not a next step, and docs/errors.md
			// points the reader at the cause for this code. Fold it to one line:
			// git often emits several, including its own "hint:" lines, which
			// would otherwise land flush-left and read as rdk's output. It is
			// empty exactly when git never ran, so only append it when there is
			// something to say.
			if detail := strings.Join(strings.Fields(string(out)), " "); detail != "" {
				err = fmt.Errorf("%w: %s", err, detail)
			}
			return res, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodeGitInit,
				Summary: "git init failed",
				Hint:    "check that git is installed and the directory is writable",
				Attrs:   []diag.Attr{diag.Str("dir", dir)},
			})
		}
		// git documents that running `git init` in an existing repository is
		// safe — it just reinitializes it — so exit 0 here proves only that the
		// git binary ran, not that git can actually use the directory. The
		// common way that gap opens up is safe.directory: it rejects a repo
		// owned by someone else with "detected dubious ownership" even though
		// `git init` itself still exits 0. Prove usability instead of assuming
		// it, or rdk seeds the config and reports the repo ready while every
		// later git command keeps failing.
		if !isRepoRoot(dir) {
			_, out, err := repoToplevel(dir)
			if err == nil {
				// isRepoRoot can only be false here for a toplevel mismatch, not
				// a rev-parse failure — repoToplevel just said as much.
				err = fmt.Errorf("git toplevel for %s does not match it", dir)
			}
			// Same one-line folding as the git-init failure above, for the same
			// reason: git's explanation is the actionable part — it names the
			// exact `git config --global --add safe.directory …` to run — but it
			// spans several lines, some starting "hint:", which would otherwise
			// land flush-left and read as rdk's own output.
			if detail := strings.Join(strings.Fields(string(out)), " "); detail != "" {
				err = fmt.Errorf("%w: %s", err, detail)
			}
			return res, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodeGitUnusable,
				Summary: "git init reported success, but the directory is still not a usable git repository",
				Hint:    "read the cause; git names the command to run, then re-run 'rdk init'",
				Attrs:   []diag.Attr{diag.Str("dir", dir)},
			})
		}
	}
	name := projectName(filepath.Base(dir))
	existed := false
	if entries, err := store.ReadDir("rdk"); err == nil {
		for _, e := range entries {
			existed = existed || e.Name == "config.yaml"
		}
	}
	var repository string
	if raw, ok := originURL(dir); ok {
		repository, _ = repositoryFromRemote(raw)
	}
	content, err := renderSeedConfig(seedConfig, name, repository)
	if err != nil {
		return res, err
	}
	if err := seed(store, "rdk/config.yaml", []byte(content), "cannot seed the config"); err != nil {
		return res, err
	}
	if !existed { // an existing config is the user's, and keeps its name
		res.ProjectName, res.ProjectNameDiffers = name, name != filepath.Base(dir)
		res.Repository = repository
	}
	return res, seedGoMod(store, dir, opts, &res)
}

// seed creates a user-owned file once, mapping repofs's errors to rdk's
// diagnostics. Shared by every seed so they cannot drift apart.
func seed(store repofs.Store, path string, content []byte, summary string) error {
	err := store.Seed(path, content)
	if err == nil {
		return nil
	}
	if errors.Is(err, repofs.ErrUnsafePath) {
		// The generic seed-failed hint ("check permissions") would send the
		// reader nowhere useful: the fix is not permissions, it's a specific
		// symlink somewhere above the path that has to go. The cause names it.
		return diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeUnsafePath,
			File:    path,
			Summary: summary,
			Hint:    "remove or rename the path named above, then re-run 'rdk init'",
		})
	}
	if errors.Is(err, repofs.ErrSeedTarget) {
		return diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeSeedNotAFile,
			File:    path,
			Summary: summary,
			Hint:    "remove or rename it, then re-run 'rdk init'",
		})
	}
	return diag.Wrap(err, diag.Diagnostic{
		Code:    diag.CodeSeedFailed,
		File:    path,
		Summary: summary,
		Hint:    "check permissions and free space",
	})
}

// goModExists reports whether go.mod is already there, asking the store so
// that this agrees with Store.Seed (which treats a file or a symlink as
// already seeded) rather than with a direct stat. A directory is not "there":
// it falls through to Seed, which reports seed-not-a-file.
func goModExists(store repofs.Store) (bool, error) {
	entries, err := store.ReadDir(".")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	for _, e := range entries {
		if e.Name == "go.mod" && !e.IsDir {
			return true, nil
		}
	}
	return false, nil
}

// seedGoMod seeds go.mod with the module path from --module or the git remote.
// An existing go.mod is the user's and is never read or changed here.
func seedGoMod(store repofs.Store, dir string, opts Options, res *Result) error {
	exists, err := goModExists(store)
	if err != nil {
		return diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeSeedFailed,
			File:    "go.mod",
			Summary: "cannot check for go.mod",
			Hint:    "check permissions",
		})
	}
	if exists {
		res.ModuleIgnored = opts.ModuleGiven
		return nil
	}
	path := opts.Module
	if !opts.ModuleGiven {
		var ok bool
		if path, ok = moduleFromRemote(dir); !ok {
			// A repo that never holds a Lambda has no use for go.mod, so this
			// warns rather than fails. Neither the remote's URL nor git's
			// stderr is quoted: a URL can carry credentials.
			res.Warnings = append(res.Warnings, diag.Diagnostic{
				Code:    diag.CodeModulePathUnknown,
				Summary: "go.mod not seeded: no --module given and no usable git remote 'origin'",
				Hint:    "rdk init --module <path>",
			})
			return nil
		}
	}
	ver := opts.GoVersion
	if ver == "" {
		ver = runtime.Version()
	}
	content := "module " + path + "\n\ngo " + goDirectiveVersion(ver) + "\n"
	if err := seed(store, "go.mod", []byte(content), "cannot seed go.mod"); err != nil {
		return err
	}
	res.GoModSeeded = true
	return nil
}

// fallbackGoVersion is used when the toolchain version has no recognisable
// form; it is the language version rdk itself is built with.
const fallbackGoVersion = "1.26"

var goVersionRE = regexp.MustCompile(`go(\d+\.\d+(?:\.\d+)?(?:rc\d+|beta\d+)?)`)

// goDirectiveVersion turns runtime.Version() into a go.mod "go" version.
// "go1.26.1" gives "1.26.1". Release candidates ("go1.26rc1") keep their
// suffix, which go.mod accepts. Development builds ("devel go1.27-abc123 ...")
// and experiment suffixes ("go1.26.1 X:foo") yield the first go1.N[.P] found.
// Anything else falls back rather than writing a go.mod the go command would
// reject.
func goDirectiveVersion(v string) string {
	if m := goVersionRE.FindStringSubmatch(v); m != nil {
		return m[1]
	}
	return fallbackGoVersion
}

// moduleFromRemote asks git for origin's URL and derives a module path.
// stdout is the only data; stderr is discarded (see repoToplevel).
func moduleFromRemote(dir string) (string, bool) {
	raw, ok := originURL(dir)
	if !ok {
		return "", false
	}
	return modulePathFromRemote(raw)
}

// originURL is git's answer for the origin remote's URL. A repository with no
// origin is the ordinary case, not an error. The URL may carry credentials, so
// callers must derive from it and never print it.
func originURL(dir string) (string, bool) {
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

// modulePathFromRemote derives host/path from a git remote URL. Credentials
// and ports are dropped (they are not part of an import path, and credentials
// must never reach a message). Local remotes (file://, plain paths) have no
// module path to derive.
func modulePathFromRemote(raw string) (string, bool) {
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
	path = strings.Trim(path, "/")
	if len(path) >= 4 && strings.EqualFold(path[len(path)-4:], ".git") {
		path = path[:len(path)-4]
	}
	// Hostnames are case-insensitive and module paths are conventionally
	// lower-case there; the path part is case-sensitive and stays as given.
	host = strings.ToLower(host)
	if host == "" || path == "" {
		return "", false
	}
	p := host + "/" + path
	if module.CheckPath(p) != nil {
		return "", false
	}
	return p, true
}

// projectName turns a directory name into a valid project name: the resource
// name rule (see schema.ResourceSlug) cut to the config's length cap, so init
// never seeds a name the config's own validation would reject.
func projectName(dir string) string { return schema.ResourceSlug(dir, config.MaxNameLen) }

// seedPlaceholder is the project name in the seed file, which init replaces.
const seedPlaceholder = "name: my-project"

// seedRepositoryPlaceholder is the commented-out repository line in the seed
// file. With a repository, init uncomments it and fills it in; without one it
// is left as the example it is, so the seed never holds an invalid value.
const seedRepositoryPlaceholder = "# repository: owner/name"

// renderSeedConfig puts the project name, and the repository when known, into
// the seed config.
func renderSeedConfig(template, name, repository string) (string, error) {
	for _, p := range []string{seedPlaceholder, seedRepositoryPlaceholder} {
		if !strings.Contains(template, p) {
			return "", diag.New(diag.Diagnostic{
				Code:    diag.CodeInternal,
				Summary: fmt.Sprintf("the seed config has no %q line to fill in", p),
				Hint:    "this is an rdk bug: report it",
			})
		}
	}
	out := strings.Replace(template, seedPlaceholder, "name: "+name, 1)
	if repository != "" {
		out = strings.Replace(out, seedRepositoryPlaceholder, "repository: "+repository, 1)
	}
	return out, nil
}

// repositoryFromRemote derives a GitHub owner/name from a git remote URL, in
// any form git accepts for GitHub (scp-like, ssh://, https://, with or without
// .git, credentials, a port or a trailing slash). It parses the host and path
// itself rather than through module-path validity, which refuses perfectly good
// GitHub names such as .github, and requires the host to be exactly github.com
// and the owner/name to pass the config's own repository rule, so init never
// seeds a value apply would reject. Nothing but the validated owner/name ever
// leaves it: the URL, which may carry credentials, is not echoed. Anything else
// (another host, a GitHub Enterprise host, a local path) is not an error, just
// no repository.
func repositoryFromRemote(raw string) (string, bool) {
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
