package clerk

import (
	"context"

	api "example.com/golden/rdk-managed/api/clerk"
	"example.com/golden/rdk-managed/httpapi"
)

// AddParcel answers POST /parcels. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.AddParcel201, api.AddParcel400, api.AddParcel403 or api.AddParcel429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) AddParcel(
	ctx context.Context, request api.AddParcelRequest,
) (api.AddParcelReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
