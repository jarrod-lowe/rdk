package app

import (
	"context"

	api "example.com/golden/rdk-managed/api/app"
	"example.com/golden/rdk-managed/httpapi"
)

// DeleteNote answers DELETE /v1/notes/{id}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.DeleteNote204, api.DeleteNote401, api.DeleteNote403, api.DeleteNote412 or api.DeleteNote429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) DeleteNote(
	ctx context.Context, request api.DeleteNoteRequest,
) (api.DeleteNoteReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
