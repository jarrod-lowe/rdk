package deploytest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// visited sets what the function of scheduled-tests has for a site that answers with the handler.
func visited(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("RDK_DEPLOY_TESTS", "yes")
	t.Setenv("RDK_SITE_SITE_URL", server.URL)
	before := client.Transport
	t.Cleanup(func() { client.Transport = before })
	client.Transport = server.Client().Transport
}

func TestASiteOpens(t *testing.T) {
	for name, tt := range map[string]struct {
		status      int
		contentType string
		header      map[string]string
		says        []string // nothing if the page opens
	}{
		"a page":                  {200, "text/html", nil, nil},
		"with a charset":          {200, "Text/HTML; charset=utf-8", nil, nil},
		"closed":                  {403, "application/xml", nil, []string{"GET /", "the status is 403", "may not read its bucket", "requests_per_address"}},
		"closed, with a page":     {403, "text/html", nil, []string{"the status is 403"}},
		"nothing there":           {404, "text/html", nil, []string{"the status is 404", "no such file", "published"}},
		"an error page":           {503, "text/html", nil, []string{"the status is 503", "not 200"}},
		"no content":              {204, "", nil, []string{"the status is 204"}},
		"somewhere else":          {301, "text/html", map[string]string{"Location": "https://other.example/?a=SECRET#b"}, []string{"the status is 301", "to other.example", "not followed"}},
		"to nowhere":              {302, "", nil, []string{"the status is 302", "not followed"}},
		"something else than one": {200, "application/json", nil, []string{"no web page", `"application/json"`}},
		"no type":                 {200, "", nil, []string{"no web page", `""`}},
	} {
		t.Run(name, func(t *testing.T) {
			visited(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/" || r.Header.Get("Authorization") != "" {
					t.Errorf("%s %s, with Authorization %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
				}
				w.Header()["Content-Type"] = nil // or Go guesses one
				if tt.contentType != "" {
					w.Header().Set("Content-Type", tt.contentType)
				}
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				if tt.status != http.StatusNoContent {
					_, _ = io.WriteString(w, "PAGE")
				}
			})
			got := run(t, func(t testing.TB) { NewSite(t, "RDK_SITE_SITE_URL").Get("/").Opened() })
			if (got.failed == "") != (len(tt.says) == 0) || strings.Contains(got.failed, "SECRET") || strings.Contains(got.failed, "PAGE") {
				t.Errorf("says %q", got.failed)
			}
			for _, want := range tt.says {
				if !strings.Contains(got.failed, want) {
					t.Errorf("%q does not say %q", got.failed, want)
				}
			}
		})
	}
}

// A test of the user's own can look at any file.
func TestAFileOfASite(t *testing.T) {
	visited(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = io.WriteString(w, r.URL.RequestURI())
	})
	got := run(t, func(t testing.TB) {
		page := NewSite(t, "RDK_SITE_SITE_URL").Get("/docs/a%20b.pdf?v=1")
		if page.Status != 200 || page.Header.Get("Content-Type") != "application/pdf" || string(page.Body) != "/docs/a%20b.pdf?v=1" {
			t.Errorf("%d %v %s", page.Status, page.Header, page.Body)
		}
	})
	if got.failed != "" {
		t.Error(got.failed)
	}
	if got := run(t, func(t testing.TB) { NewSite(t, "RDK_SITE_SITE_URL").Get("docs") }); !strings.Contains(got.failed, `"docs"`) || !strings.Contains(got.failed, "begin with a /") {
		t.Errorf("a path with no slash: %q", got.failed)
	}
}

func TestASiteThatDoesNotAnswer(t *testing.T) {
	clock(t)
	t.Setenv("RDK_DEPLOY_TESTS", "yes")
	t.Setenv("RDK_SITE_SITE_URL", "https://127.0.0.1:1")
	if got := run(t, func(t testing.TB) { NewSite(t, "RDK_SITE_SITE_URL").Get("/") }); !strings.Contains(got.failed, "GET /: no answer") {
		t.Errorf("%q", got.failed)
	}
	// Anywhere else there is no site to visit.
	t.Setenv("RDK_DEPLOY_TESTS", "")
	if got := run(t, func(t testing.TB) { NewSite(t, "RDK_SITE_SITE_URL").Get("/") }); got.skipped == "" || got.failed != "" {
		t.Errorf("%+v", got)
	}
}
