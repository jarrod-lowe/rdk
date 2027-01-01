package customers

import (
	"context"

	api "example.com/golden/rdk-managed/api/customers"
	"example.com/golden/rdk-managed/httpapi"
)

// GetCustomer answers GET /customers/{id}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.GetCustomer200, api.GetCustomer400, api.GetCustomer403 or api.GetCustomer429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) GetCustomer(
	ctx context.Context, request api.GetCustomerRequest,
) (api.GetCustomerReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
