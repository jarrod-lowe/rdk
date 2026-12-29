package sender

import (
	"context"

	"example.com/golden/rdk-managed/queue"
)

// Outbox handles one message of the queue outbox. rdk created this file once; from now on it
// is yours, and rdk will not touch it again.
//
// Return nil when the message is done. An error means that it failed: it is tried again after
// a wait, and set aside after the last try. The log then has the error's text, so leave out of
// it what is in the message. A message can come twice, and not in the order of sending.
func (h *Handler) Outbox(ctx context.Context, m queue.Message[Email]) error {
	return queue.ErrNotImplemented // so the message fails, and is not lost
}
