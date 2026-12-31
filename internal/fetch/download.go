package fetch

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/jarrod-lowe/rdk/internal/ghrepo"
)

const (
	// maxSize is the largest file. rdk reads no larger document.
	maxSize = 2 << 20
	// maxArchive is the largest archive of a repository, which has every file of it, compressed.
	maxArchive = 32 << 20
	// maxTime is how long one file can take, with every redirect.
	maxTime = 30 * time.Second
	// maxGHTime leaves some of that for asking without gh.
	maxGHTime    = 15 * time.Second
	maxRedirects = 5
)

// Getter gets the file at an address. Its error never holds a key: not one in the address, and
// nothing that a server or gh said.
type Getter func(ctx context.Context, address string) ([]byte, error)

// Download gets a file over https. One of github.com's it asks gh for first, which has the
// person's login, so that a private repository's can be read.
func Download(ctx context.Context, address string) ([]byte, error) {
	return downloader{transport: http.DefaultTransport, gh: runGH}.get(ctx, address)
}

type downloader struct {
	transport http.RoundTripper
	gh        func(ctx context.Context, most int, args ...string) ([]byte, error)
}

func (d downloader) get(ctx context.Context, address string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, maxTime)
	defer cancel()
	u, err := url.Parse(address)
	if err != nil {
		return nil, errors.New("it is not an address")
	}
	var arguments []string // for gh
	everybody, most := u, maxSize
	if file, ok := gitHubFile(u); ok {
		arguments, everybody = file.arguments(), file.raw()
	} else if repository, tag, ok := gitHubArchive(u); ok {
		arguments, most = archiveArguments(repository, tag), maxArchive
	} else {
		return d.https(ctx, u, maxSize)
	}
	// gh fails if it is not there or has no login, and also if the login may not read the file:
	// then the file can still be one for everybody.
	if raw, err := d.gh(ctx, most, arguments...); err == nil {
		return raw, nil
	}
	raw, err := d.https(ctx, everybody, most)
	if err != nil {
		return nil, fmt.Errorf("%w. If the repository is private, run gh auth login, and check that gh can read it", err)
	}
	return raw, nil
}

func (d downloader) https(ctx context.Context, u *url.URL, most int) ([]byte, error) {
	if err := safe(u); err != nil {
		return nil, err
	}
	client := http.Client{Transport: d.transport, CheckRedirect: func(next *http.Request, before []*http.Request) error {
		if len(before) > maxRedirects {
			return refusal("it goes from one address to another too many times")
		}
		next.Header.Del("Referer") // it would hold what is after the ?, which can be a key
		return safe(next.URL)
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("it is not an address")
	}
	request.Header.Set("User-Agent", "rdk")
	request.Header.Set("Accept", "application/json, application/yaml, */*;q=0.5")
	answer, err := client.Do(request)
	if err != nil {
		return nil, plain(ctx, u, err)
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered with the status %d", u.Host, answer.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(answer.Body, int64(most)+1))
	if err != nil {
		return nil, plain(ctx, u, err)
	}
	if len(raw) > most {
		return nil, tooLarge(most)
	}
	return raw, nil
}

// tooLarge is the error for a file with more than so many bytes.
type tooLarge int

func (most tooLarge) Error() string { return fmt.Sprintf("it is larger than %d MiB", int(most)>>20) }

// safe refuses an address that is not https, or that has a login in it. A server can send rdk to one.
func safe(u *url.URL) error {
	switch {
	case u.Scheme != "https":
		return refusal(fmt.Sprintf("it goes to %s, over %s and not https", quoted(u.Host), quoted(u.Scheme)))
	case u.User != nil:
		return refusal("it goes to an address with a user name in it, at " + quoted(u.Host))
	}
	return nil
}

// plain is an error without the address, which the one of net/http has all of. One that is inside
// it can have what a server sent, such as the next address with a key in it. So only errors of rdk's
// own, of the network and of certificates are shown.
func plain(ctx context.Context, u *url.URL, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s did not answer in %d seconds", u.Host, int(maxTime.Seconds()))
	}
	var (
		own         refusal
		network     *net.OpError
		certificate *tls.CertificateVerificationError
	)
	switch {
	case errors.As(err, &own):
		return own
	case errors.As(err, &network):
		return errors.New(quoted(network.Error()))
	case errors.As(err, &certificate):
		return errors.New(quoted(certificate.Error()))
	}
	return fmt.Errorf("%s gave no answer that can be used", u.Host)
}

// refusal is why rdk does not go on to an address. It has nothing of the address but the host.
type refusal string

func (r refusal) Error() string { return string(r) }

// quoted is text that can be somebody else's: short, and in printable ASCII.
func quoted(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return ' '
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// repositoryFile is one file of a repository on github.com.
type repositoryFile struct {
	repository string // owner/name
	ref        string // a branch, a tag or a commit; or refs/heads/<branch>, refs/tags/<tag>
	path       []string
}

var refRE = regexp.MustCompile(`^[0-9A-Za-z_][0-9A-Za-z._+@=-]*$`)

// gitHubFile reads the address of a file as a browser has it, on github.com/<owner>/<name>/blob/
// or /raw/, or on raw.githubusercontent.com. The name of a branch ends at the first /, as the
// address does not say where it does.
func gitHubFile(u *url.URL) (repositoryFile, bool) {
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	switch strings.ToLower(u.Host) {
	case "github.com", "www.github.com":
		if len(parts) < 5 || parts[2] != "blob" && parts[2] != "raw" {
			return repositoryFile{}, false
		}
		parts = append(parts[:2:2], parts[3:]...)
	case "raw.githubusercontent.com":
		if len(parts) < 4 {
			return repositoryFile{}, false
		}
	default:
		return repositoryFile{}, false
	}
	out := repositoryFile{repository: parts[0] + "/" + parts[1], ref: parts[2], path: parts[3:]}
	if parts[2] == "refs" {
		if len(parts) < 6 || parts[3] != "heads" && parts[3] != "tags" || !refRE.MatchString(parts[4]) {
			return repositoryFile{}, false
		}
		out.ref, out.path = strings.Join(parts[2:5], "/"), parts[5:]
	} else if !refRE.MatchString(out.ref) {
		return repositoryFile{}, false
	}
	if !ghrepo.ValidRepository(out.repository) || strings.HasPrefix(out.repository, "-") {
		return repositoryFile{}, false
	}
	for _, p := range out.path {
		if p == "" || p == "." || p == ".." {
			return repositoryFile{}, false
		}
	}
	return out, true
}

func (f repositoryFile) escaped() string {
	var parts []string
	for _, p := range f.path {
		parts = append(parts, url.PathEscape(p))
	}
	return strings.Join(parts, "/")
}

// arguments are for gh. None begins with a dash that is not rdk's own, and gh fills in nothing in
// braces, as they are escaped.
func (f repositoryFile) arguments() []string {
	return []string{"api", "--hostname", "github.com", "--method", "GET", "-H", "Accept: application/vnd.github.raw+json",
		"repos/" + f.repository + "/contents/" + f.escaped() + "?ref=" + url.QueryEscape(f.ref)}
}

// raw is where the file is for everybody.
func (f repositoryFile) raw() *url.URL {
	escaped := "/" + f.repository + "/" + f.ref + "/" + f.escaped()
	return &url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: "/" + f.repository + "/" + f.ref + "/" + strings.Join(f.path, "/"), RawPath: escaped}
}

var archiveRE = regexp.MustCompile(`^/([^/]+/[^/]+)/tar\.gz/refs/tags/([^/]+)$`)

// gitHubArchive reads the address of everything in a repository at a tag (externalpolicies.Source).
func gitHubArchive(u *url.URL) (repository, tag string, ok bool) {
	m := archiveRE.FindStringSubmatch(u.Path)
	if u.Host != "codeload.github.com" || m == nil || !ghrepo.ValidRepository(m[1]) || !refRE.MatchString(m[2]) {
		return "", "", false
	}
	return m[1], m[2], true
}

// archiveArguments are for gh. The whole name of the tag is there, as a branch can have the same short one.
func archiveArguments(repository, tag string) []string {
	return []string{"api", "--hostname", "github.com", "--method", "GET", "repos/" + repository + "/tarball/refs/tags/" + url.PathEscape(tag)}
}

// runGH runs the gh CLI, if it is there, and takes at most so many bytes from it. The error never carries what it said, which could name an
// account or hold a key.
func runGH(ctx context.Context, most int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, maxGHTime)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	cmd.WaitDelay = time.Second
	out := &limited{most: most}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		if out.over {
			return nil, tooLarge(most)
		}
		return nil, errors.New("gh could not get the file")
	}
	return out.got.Bytes(), nil
}

// limited is a buffer that fails when it has too much, which ends the program that writes to it.
type limited struct {
	got  bytes.Buffer // not embedded, as its ReadFrom has no limit
	most int
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	if l.got.Len()+len(p) > l.most {
		l.over = true
		return 0, tooLarge(l.most)
	}
	return l.got.Write(p)
}
