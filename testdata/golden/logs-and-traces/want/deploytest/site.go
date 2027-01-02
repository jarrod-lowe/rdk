package deploytest

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Site is one website, for tests that ask for its files as anybody can: nothing is signed, and there is no
// login. It is no browser, so no script runs, and nothing that a page needs is loaded with it.
type Site struct {
	t   testing.TB
	url string
}

// NewSite is the site whose address is in a variable. It skips the test when there is no environment to
// test.
func NewSite(t testing.TB, variable string) Site {
	t.Helper()
	return Site{t: t, url: strings.TrimSuffix(value(t, variable), "/")}
}

// Page is what the site answers: a page, any other file, or a refusal.
type Page struct {
	Status int
	Header http.Header
	Body   []byte

	t    testing.TB
	path string
}

// Get asks for a path of the site, such as / for the front page, and fails the test if there is no answer.
// It does not follow a redirect, which is an answer like others: the address that the tests have is the one
// that people use, so the site has no reason to send anybody elsewhere.
func (s Site) Get(path string) *Page {
	s.t.Helper()
	if !strings.HasPrefix(path, "/") {
		s.t.Fatalf("GET %q: a path has to begin with a /", path)
	}
	request, err := http.NewRequestWithContext(s.t.Context(), http.MethodGet, s.url+path, nil)
	if err != nil {
		s.t.Fatalf("GET %s: %v", path, err)
	}
	answer, err := reach(request, func(why error) {
		s.t.Logf("GET %s: the site's name is not ready everywhere yet (%v). It is tried again for up to %s", path, why, patience.limit)
	})
	if err != nil {
		s.t.Fatalf("GET %s: no answer: %v", path, err)
	}
	defer func() { _ = answer.Body.Close() }()
	body, err := io.ReadAll(answer.Body)
	if err != nil {
		s.t.Fatalf("GET %s: reading the answer: %v", path, err)
	}
	return &Page{Status: answer.StatusCode, Header: answer.Header, Body: body, t: s.t, path: path}
}

// Opened fails the test unless the answer is a web page: the status 200, and the type text/html. An error
// page has another status, whatever it shows. The messages do not show the page.
func (p *Page) Opened() {
	p.t.Helper()
	switch {
	case p.Status == http.StatusForbidden:
		p.t.Fatalf("GET %s: the status is 403, so nobody can open it: the CDN may not read its bucket, or its firewall refuses this address, as it sent more than requests_per_address", p.path)
	case p.Status == http.StatusNotFound:
		p.t.Fatalf("GET %s: the status is 404, as there is no such file in the bucket. Either it is not published yet, or the site has no page here. For / the file is index.html", p.path)
	case p.Status >= 300 && p.Status < 400:
		p.t.Fatalf("GET %s: the status is %d, which sends people%s. It is not followed, as the address of the tests has to be the one where the site is", p.path, p.Status, p.elsewhere())
	case p.Status != http.StatusOK:
		p.t.Fatalf("GET %s: the status is %d, and not 200", p.path, p.Status)
	}
	given := p.Header.Get("Content-Type")
	if kind, _, _ := mime.ParseMediaType(given); kind != "text/html" {
		p.t.Fatalf("GET %s: this is no web page, as its Content-Type is %q and not text/html", p.path, given)
	}
}

// elsewhere is the host that a redirect leads to. The rest of the address could have anything in it.
func (p *Page) elsewhere() string {
	to, err := url.Parse(p.Header.Get("Location"))
	if err != nil || to.Host == "" {
		return " to another address"
	}
	return " to " + to.Host
}
