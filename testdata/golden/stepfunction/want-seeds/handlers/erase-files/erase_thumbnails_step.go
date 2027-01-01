package erasefiles

import (
	"context"

	"example.com/golden/rdk-managed/step"
)

// EraseThumbnails does the step "EraseThumbnails" of the step function close-account. rdk created this file once; from
// now on it is yours, and rdk will not touch it again.
//
// What it returns is the step's result, as JSON.
//
// An error means that the step failed. It is then tried again, as the step's Retry or the policy says, and after the
// last try the job fails. So it must be safe to do twice. AWS keeps what a step gets, what it gives and the text of
// an error for 90 days: pass IDs, not content.
func (h *Handler) EraseThumbnails(ctx context.Context, input EraseJob) (Erased, error) {
	return Erased{}, step.ErrNotImplemented // so the step fails
}
