package notes

import (
	"context"

	api "example.com/golden/rdk-managed/api/notes"
	"example.com/golden/rdk-managed/httpapi"
)

// AddNote answers POST /v1/notes. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.AddNote204, api.AddNote401, api.AddNote403 or api.AddNote429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) AddNote(
	ctx context.Context, request api.AddNoteRequest,
) (api.AddNoteReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
