package mail

import (
	"context"

	api "example.com/m/rdk-managed/api/mail"
	"example.com/m/rdk-managed/httpapi"
)

// ModifyThreads answers POST /threads:modify. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.ModifyThreads200, api.ModifyThreads409 or api.ModifyThreads4XX.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) ModifyThreads(
	ctx context.Context, request api.ModifyThreadsRequest,
) (api.ModifyThreadsReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
