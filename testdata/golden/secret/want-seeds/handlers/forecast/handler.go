package forecast

import (
	"context"
	"errors"

	"example.com/golden/rdk-managed/lambda/forecast/limits"
	"github.com/aws/aws-lambda-go/events"
)

// The compiler checks this line against the types in the rdk definition.
// If you change input or output there, this is where the error appears.
var _ limits.Handler[events.APIGatewayV2HTTPRequest, events.APIGatewayV2HTTPResponse] = (*Handler)(nil)

// Handler is the code behind the forecast function. rdk created this file
// once; from now on it is yours, and rdk will not touch it again.
type Handler struct{}

// New runs once per cold start: read config here. An AWS client made here has no
// credentials, as the function has none of its own: see Handle.
func New(ctx context.Context) (*Handler, error) { return &Handler{}, nil }

// Handle serves one invocation. Log with the invocation's context, as in
// slog.InfoContext(ctx, ...), so lines carry the request and trace ids. An error
// that it returns is logged for you. Handle may be called concurrently if the
// function is configured for concurrency.
//
// caller has a method for each limit in the definition, which gives credentials that can
// do only what this caller may do.
func (h *Handler) Handle(
	ctx context.Context, in events.APIGatewayV2HTTPRequest, caller limits.Limits,
) (events.APIGatewayV2HTTPResponse, error) {
	// OwnNotes: The caller's own folder
	cfg, err := caller.OwnNotes(ctx)
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	// Make AWS clients of cfg here, for this invocation only: s3.NewFromConfig(cfg), say.
	_ = cfg
	return events.APIGatewayV2HTTPResponse{}, errors.New("forecast: not implemented")
}
