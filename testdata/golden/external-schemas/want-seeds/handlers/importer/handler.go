package importer

import (
	"context"
	"errors"

	"example.com/golden/rdk-managed/lambdaruntime"
	"example.com/golden/rdk-managed/schemas"
	mailerschemas "example.com/golden/rdk-managed/schemas/mailer"
)

// The compiler checks this line against the types in the rdk definition.
// If you change input or output there, this is where the error appears.
var _ lambdaruntime.Handler[mailerschemas.Mailbox, schemas.Imported] = (*Handler)(nil)

// Handler is the code behind the importer function. rdk created this file
// once; from now on it is yours, and rdk will not touch it again.
type Handler struct{}

// New runs once per cold start: create SDK clients and read config here.
func New(ctx context.Context) (*Handler, error) { return &Handler{}, nil }

// Handle serves one invocation. Log with the invocation's context, as in
// slog.InfoContext(ctx, ...), so lines carry the request and trace ids. An error
// that it returns is logged for you. Handle may be called concurrently if the
// function is configured for concurrency.
func (h *Handler) Handle(
	ctx context.Context, in mailerschemas.Mailbox,
) (schemas.Imported, error) {
	var out schemas.Imported
	return out, errors.New("importer: not implemented")
}
