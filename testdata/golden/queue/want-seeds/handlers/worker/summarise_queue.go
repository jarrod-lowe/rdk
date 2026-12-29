package worker

import (
	"context"

	"example.com/golden/rdk-managed/lambda/worker/limits"
	"example.com/golden/rdk-managed/queue"
)

// Summarise handles one message of the queue summarise. rdk created this file once; from now on it
// is yours, and rdk will not touch it again.
//
// Return nil when the message is done. An error means that it failed: it is tried again after
// a wait, and set aside after the last try. The log then has the error's text, so leave out of
// it what is in the message. A message can come twice, and not in the order of sending.
//
// caller has a method for each limit in the function's definition, which gives credentials that
// can do only what this message may. The function has no others.
func (h *Handler) Summarise(ctx context.Context, m queue.Message[SummaryJob], caller limits.Limits) error {
	return queue.ErrNotImplemented // so the message fails, and is not lost
}
