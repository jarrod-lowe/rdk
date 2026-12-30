package ingest

import (
	"context"

	api "example.com/limitsbypath/rdk-managed/api/ingest"
	"example.com/limitsbypath/rdk-managed/httpapi"
)

// The compiler checks this line against the calls in the API's document. If you add or
// change one there, this is where the error appears.
var _ api.Calls = (*Handler)(nil)

// Problem makes the answer to a request that none of your methods answered: one that is
// not what the API's document says, or one whose method returned an error. Change it to
// give your API's own format. Nothing in p comes from the request, so all of it can be
// sent; the status stays that of p. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
func (h *Handler) Problem(ctx context.Context, p httpapi.Problem) httpapi.ProblemReply {
	return httpapi.ProblemReply{
		ContentType: "application/problem+json", // RFC 9457
		Body: struct {
			Status int                   `json:"status"`
			Title  string                `json:"title"`
			Detail string                `json:"detail,omitempty"`
			Errors []httpapi.FieldDetail `json:"errors,omitempty"`
		}{p.Status, p.Title, p.Detail, p.Fields},
	}
}
