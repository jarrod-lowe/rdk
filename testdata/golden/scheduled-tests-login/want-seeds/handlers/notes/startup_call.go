package notes

import (
	"context"

	api "example.com/golden/rdk-managed/api/notes"
	"example.com/golden/rdk-managed/httpapi"
)

// Startup answers GET /v1/startup. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.Startup200, api.Startup401, api.Startup403 or api.Startup429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) Startup(
	ctx context.Context, request api.StartupRequest,
) (api.StartupReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
