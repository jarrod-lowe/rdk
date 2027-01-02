package askowner

import (
	"context"

	"example.com/golden/rdk-managed/schemas"
	"example.com/golden/rdk-managed/step"
)

// AskOwner does the step "AskOwner" of the step function close-account. rdk created this file once; from
// now on it is yours, and rdk will not touch it again.
//
// It asks for an answer, such as by sending someone a link with the token, and returns. The job then waits, until
// a function that connects to close-account with the profile answer gives it, or the step's time runs out.
// Whoever has the token can answer, so treat it as a secret, and never log it.
//
// An error means that nobody was asked. It is then tried again, as the step's Retry or the policy says, and after the
// last try the job fails. So it must be safe to do twice. AWS keeps what a step gets, what it gives and the text of
// an error for 90 days: pass IDs, not content.
func (h *Handler) AskOwner(ctx context.Context, input schemas.EraseJob, token step.Token) error {
	return step.ErrNotImplemented // so the step fails
}
