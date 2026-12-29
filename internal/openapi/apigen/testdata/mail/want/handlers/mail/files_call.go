package mail

import (
	"context"

	"example.com/m/rdk-managed/httpapi"
	"github.com/aws/aws-lambda-go/events"
)

// Files answers GET /files/{path+}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// It takes every path from there on, so rdk checks only that the caller is a role of this
// account, which httpapi.CallerOf names. Check the rest of the request here.
func (h *Handler) Files(
	ctx context.Context, request events.APIGatewayV2HTTPRequest,
) (events.APIGatewayV2HTTPResponse, error) {
	return events.APIGatewayV2HTTPResponse{}, httpapi.ErrNotImplemented // the caller gets a 501
}
