package pageconfig

import (
	"context"
	"errors"

	"example.com/golden/rdk-managed/lambdaruntime"
	"github.com/aws/aws-lambda-go/events"
)

// The compiler checks this line against the types in the rdk definition.
// If you change input or output there, this is where the error appears.
var _ lambdaruntime.Handler[events.APIGatewayV2HTTPRequest, events.APIGatewayV2HTTPResponse] = (*Handler)(nil)

// Handler is the code behind the page-config function. rdk created this file
// once; from now on it is yours, and rdk will not touch it again.
type Handler struct{}

// New runs once per cold start: create SDK clients and read config here.
func New(ctx context.Context) (*Handler, error) { return &Handler{}, nil }

// Handle serves one invocation. Log with the invocation's context, as in
// slog.InfoContext(ctx, ...), so lines carry the request and trace ids. An error
// that it returns is logged for you. Handle may be called concurrently if the
// function is configured for concurrency.
func (h *Handler) Handle(
	ctx context.Context, in events.APIGatewayV2HTTPRequest,
) (events.APIGatewayV2HTTPResponse, error) {
	return events.APIGatewayV2HTTPResponse{}, errors.New("page-config: not implemented")
}
