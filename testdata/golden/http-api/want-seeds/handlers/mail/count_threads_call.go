package mail

import (
	"context"

	api "example.com/golden/rdk-managed/api/mail"
	"example.com/golden/rdk-managed/httpapi"
)

// CountThreads answers GET /v1/threads/count. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.CountThreads200, api.CountThreads403 or api.CountThreads429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) CountThreads(
	ctx context.Context, request api.CountThreadsRequest,
) (api.CountThreadsReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
