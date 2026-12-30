package mail

import (
	"context"

	api "example.com/golden/rdk-managed/api/mail"
	"example.com/golden/rdk-managed/httpapi"
)

// PrepareMessage answers POST /v1/messages/{type}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.PrepareMessage204, api.PrepareMessage403, api.PrepareMessage404 or api.PrepareMessage429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) PrepareMessage(
	ctx context.Context, request api.PrepareMessageRequest,
) (api.PrepareMessageReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
