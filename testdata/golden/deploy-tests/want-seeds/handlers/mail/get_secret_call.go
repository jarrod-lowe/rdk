package mail

import (
	"context"

	api "example.com/golden/rdk-managed/api/mail"
	"example.com/golden/rdk-managed/httpapi"
)

// GetSecret answers GET /threads/{id}/secret. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.GetSecret200, api.GetSecret403 or api.GetSecret429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) GetSecret(
	ctx context.Context, request api.GetSecretRequest,
) (api.GetSecretReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
