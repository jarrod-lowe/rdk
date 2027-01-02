package customers

import (
	"context"

	api "example.com/golden/rdk-managed/api/customers"
	"example.com/golden/rdk-managed/httpapi"
)

// MoveCustomer answers PUT /customers/{id}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.MoveCustomer204, api.MoveCustomer400, api.MoveCustomer403 or api.MoveCustomer429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) MoveCustomer(
	ctx context.Context, request api.MoveCustomerRequest,
) (api.MoveCustomerReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
