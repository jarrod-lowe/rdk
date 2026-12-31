package nightly

import (
	"context"

	"example.com/golden/rdk-managed/schedule"
)

// DailySweep does one run of the schedule daily-sweep. rdk created this file once; from now on it is
// yours, and rdk will not touch it again.
//
// run.DueAt is when the run was due, in UTC. Return nil when it is done. After an error AWS tries twice more,
// one and then two minutes later. Then the run is lost, and the function's alarm goes off. A run can come
// twice, or start while the last one still goes on.
func (h *Handler) DailySweep(ctx context.Context, run schedule.Run) error {
	return schedule.ErrNotImplemented // so the run fails, and its alarm says so
}
