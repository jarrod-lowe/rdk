package ingest

import (
	"context"

	api "example.com/limitsbypath/rdk-managed/api/ingest"
	"example.com/limitsbypath/rdk-managed/httpapi"
	"example.com/limitsbypath/rdk-managed/lambda/ingest/limits"
)

// ResolveAddresses answers POST /types/{type}/addresses:resolve. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.ResolveAddresses204, api.ResolveAddresses403 or api.ResolveAddresses429.
// An error is logged, and the caller gets a 500 that does not show it.
//
// caller has a method for each limit in the definition, which gives credentials that can do
// only what this caller may do. The function has no others.
func (h *Handler) ResolveAddresses(
	ctx context.Context, request api.ResolveAddressesRequest, caller limits.Limits,
) (api.ResolveAddressesReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
