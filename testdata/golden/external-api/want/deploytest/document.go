package deploytest

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
)

// documentPath is where an API made by rdk answers with its OpenAPI document, to anyone.
const documentPath = "/openapi.json"

// maxDocument is the largest document that rdk reads.
const maxDocument = 2 << 20

// Document is the copy of an API's OpenAPI document that the project was checked with.
type Document struct {
	Files fs.FS
	// Paths are the copies, by the type of environment that each is for. The one for any other
	// type is default.
	Paths map[string]string
	// Calls are the operationIds of the calls that the definition names.
	Calls []string
	// Compare says what differs between the copy and the API's own document: sentences about the
	// calls, and about the rest, and the version that each says it is.
	Compare func(saved, live []byte, calls []string) (changed, others []string, was, is string, err error)
}

// Unchanged compares the copy with the document that the API gives now. It fails the test if a call
// that the definition names has changed or gone. Anything else is a line in the log: another
// change, or an API that gives no document.
func (c Client) Unchanged(d Document) {
	c.t.Helper()
	path, ok := d.Paths[EnvironmentType(c.t)]
	if !ok {
		path = d.Paths["default"]
	}
	saved, err := fs.ReadFile(d.Files, path)
	if err != nil {
		c.t.Fatalf("there is no copy of the API's document for this type of environment: run rdk apply: %v", err)
	}
	unchecked := func(why string) {
		c.t.Helper()
		c.t.Logf("warning: GET %s was not compared with the copy: %s", documentPath, why)
	}
	live, status, err := c.document(c.t.Context())
	switch {
	case err != nil:
		unchecked(err.Error())
		return
	case status == http.StatusNotFound:
		unchecked("the API has no such address, as one that rdk does not make may not")
		return
	case status != http.StatusOK:
		unchecked(fmt.Sprintf("the status is %d", status))
		return
	}
	changed, others, was, is, err := d.Compare(saved, live, d.Calls)
	if err != nil {
		unchecked(err.Error())
		return
	}
	for _, text := range others {
		c.t.Logf("warning: the API is not as in the copy (version %s then, %s now): %s. Run rdk fetch", was, is, text)
	}
	for _, text := range changed {
		c.t.Errorf("the API is not as in the copy (version %s then, %s now): %s. Run rdk fetch and rdk apply, and correct what uses it", was, is, text)
	}
}

// document asks for the document without a signature, and again if the API is busy. reach has
// waited already for a name that is not ready.
func (c Client) document(ctx context.Context) (body []byte, status int, err error) {
	for try := 1; ; try++ {
		body, status, err = c.getDocument(ctx)
		if try == 3 || neverSent(err) || err == nil && status != http.StatusTooManyRequests && status < http.StatusInternalServerError {
			return body, status, err
		}
		if err := again(ctx, pause); err != nil {
			return nil, 0, err
		}
	}
}

// again waits before the next try.
var again = sleep

func (c Client) getDocument(ctx context.Context) ([]byte, int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+documentPath, nil)
	if err != nil {
		return nil, 0, err
	}
	answer, err := reach(request, func(why error) {
		c.t.Logf("GET %s: the API's name is not ready everywhere yet (%v). It is tried again for up to %s", documentPath, why, patience.limit)
	})
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = answer.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(answer.Body, maxDocument+1))
	if err != nil {
		return nil, 0, fmt.Errorf("reading the answer: %w", err)
	}
	if len(body) > maxDocument {
		return nil, 0, fmt.Errorf("it is larger than %d MiB", maxDocument>>20)
	}
	return body, answer.StatusCode, nil
}
