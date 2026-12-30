package app

import (
	"context"

	"example.com/golden/rdk-managed/httpapi"
	"github.com/aws/aws-lambda-go/events"
)

// ChangeOther answers ANY /v1/{path+}. rdk created this file once; from now on it is yours,
// and rdk will not touch it again.
//
// It takes every path from there on, so rdk checks only the login token, and
// httpapi.LoginOf says whose it is. Check the rest of the request here.
func (h *Handler) ChangeOther(
	ctx context.Context, request events.APIGatewayV2HTTPRequest,
) (events.APIGatewayV2HTTPResponse, error) {
	return events.APIGatewayV2HTTPResponse{}, httpapi.ErrNotImplemented // the caller gets a 501
}
