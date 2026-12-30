package deploytest

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jarrod-lowe/rdk/internal/openapi/apidiff"
)

const (
	thread = `"/a": {"get": {"operationId": "a", "responses": {"200": {"description": "d"}}}}`
	other  = `, "/b": {"get": {"operationId": "b", "responses": {"200": {"description": "d"}}}}`
)

func document(version, paths string) string {
	return `{"openapi": "3.1.0", "info": {"title": "t", "version": "` + version + `"}, "paths": {` + paths + `}}`
}

// What the test of a document says of each answer that the API can give.
func TestADocumentIsCompared(t *testing.T) {
	again = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { again = sleep })
	compare := func(saved, live []byte, calls []string) (changed, others []string, was, is string, err error) {
		r, err := apidiff.Compare(saved, live, calls)
		return r.Changed, r.Others, r.Before, r.After, err
	}
	for name, c := range map[string]struct {
		status       int
		live         string
		typ          string
		fails, warns string
		times        int
	}{
		"the same":         {200, document("1", thread+other), "dev", "", "", 1},
		"another in prod":  {200, document("1", thread), "prod", "", "", 1},
		"a named call":     {200, document("2", strings.Replace(thread, `"200"`, `"201"`, 1)+other), "dev", `(version "1" then, "2" now): the call "a" has changed`, "", 1},
		"the call is gone": {200, document("1", other[1:]), "dev", "not there any more", "", 1},
		"another call":     {200, document("1", thread), "dev", "", `calls that are not there any more: "b". Run rdk fetch`, 1},
		"no document":      {404, `{"message":"Not Found"}`, "dev", "", "no such address", 1},
		"refused":          {403, `{"message":"Forbidden"}`, "dev", "", "status is 403", 1},
		"busy":             {429, `{}`, "dev", "", "status is 429", 3},
		"broken":           {500, `{}`, "dev", "", "status is 500", 3},
		"a redirect":       {302, ``, "dev", "", "status is 302", 1},
		"a page":           {200, "<html>", "dev", "", "not a JSON document", 1},
		"far too large":    {200, strings.Repeat(" ", maxDocument+1), "dev", "", "larger than 2 MiB", 3},
	} {
		t.Run(name, func(t *testing.T) {
			times := 0
			deployed(t, func(w http.ResponseWriter, r *http.Request) {
				times++
				if r.URL.Path != "/openapi.json" || r.Header.Get("Authorization") != "" {
					t.Errorf("%s with %v", r.URL, r.Header)
				}
				w.Header().Set("Location", "https://elsewhere.example/")
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.live))
			})
			t.Setenv("RDK_ENVIRONMENT_TYPE", c.typ)
			got := run(t, func(t testing.TB) {
				core(t).Unchanged(Document{Files: fstest.MapFS{"d.json": {Data: []byte(document("1", thread+other))}, "p.json": {Data: []byte(document("1", thread))}},
					Paths: map[string]string{"default": "d.json", "prod": "p.json"}, Calls: []string{"a"}, Compare: compare})
			})
			logged := strings.Join(got.logged, "\n")
			if (c.fails == "") != (got.failed == "") || !strings.Contains(got.failed, c.fails) || !strings.Contains(logged, c.warns) || (c.warns == "") != (logged == "") {
				t.Errorf("it failed with %q and logged %q", got.failed, logged)
			}
			if times != c.times {
				t.Errorf("it asked %d times", times)
			}
		})
	}
}
