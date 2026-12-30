package noticesgate

import (
	"context"

	"example.com/golden/rdk-managed/channels/notices-gate"
	"example.com/golden/rdk-managed/live"
)

// Notices says whether someone may listen to a channel notices/<group> of the live updates notices.
// rdk created this file once; from now on it is yours, and rdk will not touch it again.
//
// Until you write it, it refuses everyone. l.Login is who asks: AWS and rdk have checked it. l.Channel
// is what they ask for, which they chose, so compare it with what is theirs. The answer holds until
// their connection ends. An error refuses too, and sets off the function's alarm. The log then has
// the error's text, so leave the person and the channel out of it.
func (h *Handler) Notices(ctx context.Context, l live.Listener[channels.NoticesChannel]) (live.Answer, error) {
	return live.Refuse, nil
}
