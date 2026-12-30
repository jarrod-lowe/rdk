package reports

import (
	"context"

	api "example.com/golden/rdk-managed/api/reports"
	"example.com/golden/rdk-managed/httpapi"
)

// CountNotes answers GET /v1/notes/count. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.CountNotes200, api.CountNotes403 or api.CountNotes429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) CountNotes(
	ctx context.Context, request api.CountNotesRequest,
) (api.CountNotesReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
