package notes

import (
	"context"

	"example.com/golden/rdk-managed/httpapi"
	"example.com/golden/rdk-managed/lambda/notes/limits"
	"github.com/aws/aws-lambda-go/events"
)

// Files answers ANY /v1/files/{path+}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// It takes every path from there on, so rdk checks only the login token, and
// httpapi.LoginOf says whose it is. Check the rest of the request here.
//
// caller has a method for each limit in the definition, which gives credentials that can do
// only what this caller may do. The function has no others.
func (h *Handler) Files(
	ctx context.Context, request events.APIGatewayV2HTTPRequest, caller limits.Limits,
) (events.APIGatewayV2HTTPResponse, error) {
	return events.APIGatewayV2HTTPResponse{}, httpapi.ErrNotImplemented // the caller gets a 501
}
