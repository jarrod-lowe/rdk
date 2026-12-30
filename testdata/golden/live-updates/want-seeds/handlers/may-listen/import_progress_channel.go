package maylisten

import (
	"context"

	"example.com/golden/rdk-managed/channels/may-listen"
	"example.com/golden/rdk-managed/lambda/may-listen/limits"
	"example.com/golden/rdk-managed/live"
)

// ImportProgress says whether someone may listen to a channel import-progress/<account>/<import-id> of the live updates live.
// rdk created this file once; from now on it is yours, and rdk will not touch it again.
//
// Until you write it, it refuses everyone. l.Login is who asks: AWS and rdk have checked it. l.Channel
// is what they ask for, which they chose, so compare it with what is theirs. The answer holds until
// their connection ends. An error refuses too, and sets off the function's alarm. The log then has
// the error's text, so leave the person and the channel out of it.
//
// caller has a method for each limit in the function's definition, which gives credentials that
// can do only what this person may. The function has no others.
func (h *Handler) ImportProgress(ctx context.Context, l live.Listener[channels.ImportProgressChannel], caller limits.Limits) (live.Answer, error) {
	return live.Refuse, nil
}
