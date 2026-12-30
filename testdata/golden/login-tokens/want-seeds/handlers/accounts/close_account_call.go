package accounts

import (
	"context"

	api "example.com/golden/rdk-managed/api/accounts"
	"example.com/golden/rdk-managed/httpapi"
)

// CloseAccount answers DELETE /v1/accounts/{id}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.CloseAccount204, api.CloseAccount401, api.CloseAccount403, api.CloseAccount404 or api.CloseAccount429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) CloseAccount(
	ctx context.Context, request api.CloseAccountRequest,
) (api.CloseAccountReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
