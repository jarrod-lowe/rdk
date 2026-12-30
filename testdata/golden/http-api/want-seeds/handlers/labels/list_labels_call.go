package labels

import (
	"context"

	api "example.com/golden/rdk-managed/api/labels"
	"example.com/golden/rdk-managed/httpapi"
)

// ListLabels answers GET /v1/labels. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.ListLabels200, api.ListLabels403 or api.ListLabels429.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) ListLabels(
	ctx context.Context, request api.ListLabelsRequest,
) (api.ListLabelsReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
