package indexer

import (
	"context"

	"example.com/golden/rdk-managed/queue"
	mailerschemas "example.com/golden/rdk-managed/schemas/mailer"
)

// WorkMailerEmailMoved handles one message of the queue work, of the schema mailer/email-moved. rdk created this file once; from now on it
// is yours, and rdk will not touch it again.
//
// Return nil when the message is done. An error means that it failed: it is tried again after
// a wait, and set aside after the last try. The log then has the error's text, so leave out of
// it what is in the message. A message can come twice, and not in the order of sending.
// Nothing has compared the message with its schema, so a field that the schema requires can be empty.
func (h *Handler) WorkMailerEmailMoved(ctx context.Context, m queue.Message[mailerschemas.EmailMoved]) error {
	return queue.ErrNotImplemented // so the message fails, and is not lost
}
