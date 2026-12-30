package mail

import (
	"context"

	api "example.com/golden/rdk-managed/api/mail"
	"example.com/golden/rdk-managed/httpapi"
)

// GetStartup answers GET /startup. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.GetStartup200, api.GetStartup403 or api.GetStartup429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) GetStartup(
	ctx context.Context, request api.GetStartupRequest,
) (api.GetStartupReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
