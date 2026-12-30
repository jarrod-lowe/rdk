package clients

import (
	"context"

	api "example.com/golden/rdk-managed/api/clients"
	"example.com/golden/rdk-managed/httpapi"
)

// ReportError answers POST /errors. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.ReportError204 or api.ReportError429.
// An error is logged, and the caller gets a 500 that does not show it.
//
// Anyone may make this call, and nothing says who does. So answer only with what everybody may know.
func (h *Handler) ReportError(
	ctx context.Context, request api.ReportErrorRequest,
) (api.ReportErrorReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
