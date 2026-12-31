package fetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// answers is a network where every server is the handler.
type answers http.HandlerFunc

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		return nil, errors.New("this test's network has only https")
	}
	w := httptest.NewRecorder()
	a(w, r)
	return w.Result(), nil
}

func noGH(context.Context, int, ...string) ([]byte, error) { return nil, errors.New("no gh") }

func TestDownload(t *testing.T) {
	d := downloader{gh: func(context.Context, int, ...string) ([]byte, error) { t.Error("gh was asked"); return nil, nil },
		transport: answers(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" || strings.Contains(r.Header.Get("Referer"), "s3cret") {
				t.Errorf("%s got %v", r.URL.Host, r.Header)
			}
			to := map[string]string{
				"/moved": "https://other.example/file?x=1", "/down": "http://other.example/file", "/round": "/round",
				"/login": "https://me:s3cret@other.example/file", "/strange": "https://other.example/%zz?key=s3cret",
			}[r.URL.Path]
			switch {
			case to != "":
				w.Header().Set("Location", to)
				w.WriteHeader(http.StatusFound)
			case r.URL.Path == "/none":
				http.Error(w, "s3cret", http.StatusNotFound)
			case r.URL.Path == "/large":
				_, _ = w.Write(make([]byte, maxSize+1))
			default:
				_, _ = w.Write([]byte("a file"))
			}
		})}
	for path, want := range map[string]string{
		"/file": "", "/moved": "", "/none": "a.example answered with the status 404", "/large": "larger than 2 MiB",
		"/down": "over http and not https", "/login": "with a user name in it", "/round": "too many times", "/strange": "a.example gave no answer that can be used",
	} {
		raw, err := d.get(t.Context(), "https://a.example"+path+"?key=s3cret")
		if want == "" {
			if err != nil || string(raw) != "a file" {
				t.Errorf("%s: %q, %v", path, raw, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "key=") {
			t.Errorf("%s: %v does not say %q", path, err, want)
		}
	}
	if _, err := d.get(t.Context(), "http://a.example/file"); err == nil {
		t.Error("it asked without https")
	}
}

func TestAServerThatDoesNotAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		d := downloader{gh: noGH, transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		_, err := d.get(t.Context(), "https://a.example/file")
		if err == nil || !strings.Contains(err.Error(), "did not answer in 30 seconds") || time.Since(start) != maxTime {
			t.Errorf("%v after %s", err, time.Since(start))
		}
	})
}

// Only an error that says nothing of a server's is shown whole.
func TestWhyThereIsNoAnswer(t *testing.T) {
	for want, err := range map[string]error{
		"no such host":                    &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "a.example", IsNotFound: true}},
		"connection refused":              &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED},
		"certificate":                     &tls.CertificateVerificationError{Err: x509.HostnameError{Certificate: &x509.Certificate{}, Host: "a.example"}},
		"gave no answer that can be used": errors.New(`malformed HTTP response "s3cret"`),
	} {
		d := downloader{gh: noGH, transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, err })}
		_, got := d.get(t.Context(), "https://a.example/file?key=s3cret")
		if got == nil || !strings.Contains(got.Error(), want) || strings.Contains(got.Error(), "s3cret") {
			t.Errorf("%v does not say %q", got, want)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAFileOnGitHub(t *testing.T) {
	const contents = "repos/acme-org/core/contents/"
	for address, want := range map[string][2]string{ // what gh is asked for, and where it is for everybody
		"https://github.com/acme-org/core/blob/main/rdk-managed/openapi/core.json":           {contents + "rdk-managed/openapi/core.json?ref=main", "/acme-org/core/main/rdk-managed/openapi/core.json"},
		"https://github.com/acme-org/core/raw/v1.2/a.json?raw=true":                          {contents + "a.json?ref=v1.2", "/acme-org/core/v1.2/a.json"},
		"https://github.com/acme-org/core/raw/refs/heads/main/a.json":                        {contents + "a.json?ref=refs%2Fheads%2Fmain", "/acme-org/core/refs/heads/main/a.json"},
		"https://raw.githubusercontent.com/acme-org/core/main/a%20b/%7Bowner%7D.json":        {contents + "a%20b/%7Bowner%7D.json?ref=main", "/acme-org/core/main/a%20b/%7Bowner%7D.json"},
		"https://raw.githubusercontent.com/acme-org/core/refs/tags/v1/x%3Fref=y/a%2525.json": {contents + "x%3Fref=y/a%2525.json?ref=refs%2Ftags%2Fv1", "/acme-org/core/refs/tags/v1/x%3Fref=y/a%2525.json"},
		"https://github.com/acme-org/core/releases/download/v1/openapi.json":                 {},
		"https://github.com/acme-org/core/blob/main/../../../../user/keys":                   {},
		"https://github.com/acme-org/core/blob/main/%2E%2E/%2E%2E/%2E%2E/keys":               {},
		"https://github.com/acme-org/core/blob/-X/a.json":                                    {},
		"https://github.com/-acme/core/blob/main/a.json":                                     {},
		"https://github.com/acme-org/core/blob/main//a.json":                                 {},
		"https://github.com/acme-org/core/blob/main":                                         {},
		"https://raw.githubusercontent.com/acme-org/core/refs/pull/1/head/a.json":            {},
		"https://github.com.evil.example/acme-org/core/blob/main/a.json":                     {},
		"https://github.example.com/acme-org/core/blob/main/a.json":                          {},
	} {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		file, ok := gitHubFile(u)
		if ok != (want[0] != "") {
			t.Errorf("%s: %+v, %v", address, file, ok)
		}
		if !ok {
			continue
		}
		args := file.arguments()
		if raw := file.raw(); args[len(args)-1] != want[0] || raw.String() != "https://raw.githubusercontent.com"+want[1] {
			t.Errorf("%s: %q, %s", address, args, raw)
		}
	}
}

// gh's login is used if there is one, and a public file needs none.
func TestGHFirst(t *testing.T) {
	const address = "https://github.com/acme-org/core/blob/main/a.json"
	status := http.StatusOK
	d := downloader{transport: answers(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != "https://raw.githubusercontent.com/acme-org/core/main/a.json" {
			t.Errorf("it asked for %s", r.URL)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte("public"))
	})}
	d.gh = func(context.Context, int, ...string) ([]byte, error) { return []byte("private"), nil }
	if raw, err := d.get(t.Context(), address); err != nil || string(raw) != "private" {
		t.Errorf("%q, %v", raw, err)
	}
	d.gh = noGH
	if raw, err := d.get(t.Context(), address); err != nil || string(raw) != "public" {
		t.Errorf("%q, %v", raw, err)
	}
	status = http.StatusNotFound
	if _, err := d.get(t.Context(), address); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Error(err)
	}
}

// An archive of a repository can be larger than a document. It has every file, and gh is asked for the
// tag by its whole name, as a branch can have the short one.
func TestAnArchiveOnGitHub(t *testing.T) {
	const address = "https://codeload.github.com/acme/rdk-policies/tar.gz/refs/tags/v1.2.0"
	size := maxSize + 1
	d := downloader{transport: answers(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != address {
			t.Errorf("it asked for %s", r.URL)
		}
		_, _ = w.Write(make([]byte, size))
	})}
	d.gh = func(_ context.Context, most int, args ...string) ([]byte, error) {
		if most != maxArchive || args[len(args)-1] != "repos/acme/rdk-policies/tarball/refs/tags/v1.2.0" {
			t.Errorf("%d, %q", most, args)
		}
		return []byte("private"), nil
	}
	if raw, err := d.get(t.Context(), address); err != nil || string(raw) != "private" {
		t.Errorf("%q, %v", raw, err)
	}
	d.gh = noGH
	if raw, err := d.get(t.Context(), address); err != nil || len(raw) != size {
		t.Errorf("%d bytes, %v", len(raw), err)
	}
	size = maxArchive + 1
	if _, err := d.get(t.Context(), address); !errors.Is(err, tooLarge(maxArchive)) || !strings.Contains(err.Error(), "larger than 32 MiB") {
		t.Error(err)
	}
	for _, other := range []string{
		"https://codeload.github.com/acme/rdk-policies/tar.gz/refs/heads/main", "https://codeload.github.com/acme/../tar.gz/refs/tags/v1",
		"https://codeload.github.com/acme/x/tar.gz/refs/tags/..", "https://codeload.github.com.evil.example/acme/x/tar.gz/refs/tags/v1",
	} {
		u, err := url.Parse(other)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, ok := gitHubArchive(u); ok {
			t.Errorf("%s is one", other)
		}
	}
}

// What gh says when it fails can name an account, so nobody sees it.
func TestRunGH(t *testing.T) {
	bin := t.TempDir()
	gh := func(script string) {
		if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	gh(`printf '%s,' "$@" "$GH_PROMPT_DISABLED"`)
	if raw, err := runGH(t.Context(), maxSize, "api", "x y"); err != nil || !slices.Equal(strings.Split(string(raw), ","), []string{"api", "x y", "1", ""}) {
		t.Errorf("%q, %v", raw, err)
	}
	gh("echo s3cret; echo s3cret >&2; exit 4")
	if raw, err := runGH(t.Context(), maxSize, "api"); err == nil || raw != nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("%q, %v", raw, err)
	}
	gh("head -c 3000000 /dev/zero")
	if _, err := runGH(t.Context(), maxSize, "api"); !errors.Is(err, tooLarge(maxSize)) {
		t.Error(err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := runGH(t.Context(), maxSize, "api"); err == nil {
		t.Error("there was no gh")
	}
}
