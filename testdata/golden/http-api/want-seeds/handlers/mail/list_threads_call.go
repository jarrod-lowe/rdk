package mail

import (
	"context"

	api "example.com/golden/rdk-managed/api/mail"
	"example.com/golden/rdk-managed/httpapi"
)

// ListThreads answers GET /v1/threads. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.ListThreads200, api.ListThreads403 or api.ListThreads429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) ListThreads(
	ctx context.Context, request api.ListThreadsRequest,
) (api.ListThreadsReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
