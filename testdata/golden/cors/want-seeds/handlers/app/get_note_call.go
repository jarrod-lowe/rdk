package app

import (
	"context"

	api "example.com/golden/rdk-managed/api/app"
	"example.com/golden/rdk-managed/httpapi"
)

// GetNote answers GET /v1/notes/{id}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.GetNote200, api.GetNote401, api.GetNote403, api.GetNote404 or api.GetNote429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) GetNote(
	ctx context.Context, request api.GetNoteRequest,
) (api.GetNoteReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
