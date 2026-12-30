package clients

import (
	"context"

	api "example.com/golden/rdk-managed/api/clients"
	"example.com/golden/rdk-managed/httpapi"
)

// GetClient answers GET /clients/{name}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.GetClient200, api.GetClient404 or api.GetClient429.
// An error is logged, and the caller gets a 500 that does not show it.
//
// Anyone may make this call, and nothing says who does. So answer only with what everybody may know.
func (h *Handler) GetClient(
	ctx context.Context, request api.GetClientRequest,
) (api.GetClientReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
