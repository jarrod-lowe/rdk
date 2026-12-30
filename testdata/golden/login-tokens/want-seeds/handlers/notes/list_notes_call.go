package notes

import (
	"context"

	api "example.com/golden/rdk-managed/api/notes"
	"example.com/golden/rdk-managed/httpapi"
	"example.com/golden/rdk-managed/lambda/notes/limits"
)

// ListNotes answers GET /v1/notes. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.ListNotes200, api.ListNotes401, api.ListNotes403 or api.ListNotes429.
// An error is logged, and the caller gets a 500 that does not show it.
//
// caller has a method for each limit in the definition, which gives credentials that can do
// only what this caller may do. The function has no others.
func (h *Handler) ListNotes(
	ctx context.Context, request api.ListNotesRequest, caller limits.Limits,
) (api.ListNotesReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
