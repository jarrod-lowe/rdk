package mail

import (
	"context"

	api "example.com/golden/rdk-managed/api/mail"
	"example.com/golden/rdk-managed/httpapi"
)

// RemoveLabels answers DELETE /notes/{id}/labels. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// The request has been checked against the API's document. Answer with api.RemoveLabels200.
// An error is logged, and the caller gets a 500 that does not show it.
func (h *Handler) RemoveLabels(
	ctx context.Context, request api.RemoveLabelsRequest,
) (api.RemoveLabelsReply, error) {
	return nil, httpapi.ErrNotImplemented // the caller gets a 501
}
