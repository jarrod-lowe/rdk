package machine

import (
	"context"

	api "example.com/golden/rdk-managed/api/machine"
	"example.com/golden/rdk-managed/httpapi"
)

// DropParcel answers POST /parcels. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.DropParcel200, api.DropParcel400, api.DropParcel403 or api.DropParcel429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) DropParcel(
	ctx context.Context, request api.DropParcelRequest,
) (api.DropParcelReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
