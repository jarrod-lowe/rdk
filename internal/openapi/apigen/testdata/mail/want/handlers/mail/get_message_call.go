package mail

import (
	"context"

	api "example.com/m/rdk-managed/api/mail"
	"example.com/m/rdk-managed/httpapi"
)

// GetMessage answers GET /threads/{thread_id}/messages/{number}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.GetMessage200 or api.GetMessage404.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) GetMessage(
	ctx context.Context, request api.GetMessageRequest,
) (api.GetMessageReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
