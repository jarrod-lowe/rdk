package mail

import (
	"context"

	api "example.com/golden/rdk-managed/api/mail"
	"example.com/golden/rdk-managed/httpapi"
)

// GetThread answers GET /v1/threads/{id}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.GetThread200, api.GetThread403, api.GetThread404 or api.GetThread429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) GetThread(
	ctx context.Context, request api.GetThreadRequest,
) (api.GetThreadReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
