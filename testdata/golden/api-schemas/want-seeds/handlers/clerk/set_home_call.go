package clerk

import (
	"context"

	api "example.com/golden/rdk-managed/api/clerk"
	"example.com/golden/rdk-managed/httpapi"
)

// SetHome answers PUT /home. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.SetHome200, api.SetHome400, api.SetHome403 or api.SetHome429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) SetHome(
	ctx context.Context, request api.SetHomeRequest,
) (api.SetHomeReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
