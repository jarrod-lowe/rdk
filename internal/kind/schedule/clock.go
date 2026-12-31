package schedule

import (
	"fmt"
	"time"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// When the clocks go forward, some times of the day are not there, and AWS does not run a schedule whose
// time that is: https://docs.aws.amazon.com/scheduler/latest/UserGuide/schedule-types.html#daylist-savings-time
// So rdk looks at every day on which a schedule runs, from firstYear on, and refuses a time that some day
// does not have. The years are written here, and not counted from today: the same definition has to get
// the same answer tomorrow (DD-1).
const (
	firstYear = 2027
	years     = 10
)

// day is a day on which the clocks may go forward.
type day struct {
	year  int
	month time.Month
	day   int
}

func (d day) String() string {
	return time.Date(d.year, d.month, d.day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

// has says whether the clocks show this minute of the day on the day. time.Date gives another time for one
// that they skip.
func (d day) has(minute int, in *time.Location) bool {
	hour, minute := minute/minutesInHour, minute%minutesInHour
	t := time.Date(d.year, d.month, d.day, hour, minute, 0, 0, in)
	return t.Hour() == hour && t.Minute() == minute
}

// changes is the days on which the schedule runs and the time zone's offset is another at the end than at the
// start, or on the day before: a clock can go forward at midnight.
func changes(attrs map[string]any, in *time.Location) []day {
	var out []day
	for t := time.Date(firstYear, time.January, 1, 12, 0, 0, 0, time.UTC); t.Year() < firstYear+years; t = t.AddDate(0, 0, 1) {
		d := day{t.Year(), t.Month(), t.Day()}
		_, before := time.Date(d.year, d.month, d.day-1, 12, 0, 0, 0, in).Zone()
		_, after := time.Date(d.year, d.month, d.day+1, 12, 0, 0, 0, in).Zone()
		if before != after && runsOn(attrs, d.year, d.month, d.day) {
			out = append(out, d)
		}
	}
	return out
}

// checkSkipped refuses a time that the clocks skip on a day of the schedule's.
func checkSkipped(clock, zone string, attrs map[string]any) *schema.FieldError {
	in, err := location(zone)
	if err != nil {
		return checkZone(zone) // unreachable: it is checked before
	}
	days := changes(attrs, in)
	skipped := func(minute int) (day, bool) {
		for _, d := range days {
			if !d.has(minute, in) {
				return d, true
			}
		}
		return day{}, false
	}
	hour, minute := hourMinute(clock)
	asked := hour*minutesInHour + minute
	first, bad := skipped(asked)
	if !bad {
		return nil
	}
	// The nearest that every day has. A schedule that runs every day can as well run just before midnight.
	const wholeDay = hoursInDay * minutesInHour
	_, someDays := attrs[daysField]
	_, someDates := attrs[daysOfMonthField]
	nearest := func(step int) string {
		for m := asked + step; m != asked && m > -wholeDay && m < 2*wholeDay; m += step {
			if (m < 0 || m >= wholeDay) && (someDays || someDates) {
				return ""
			}
			at := (m + wholeDay) % wholeDay
			if _, bad := skipped(at); !bad {
				return fmt.Sprintf("%02d:%02d", at/minutesInHour, at%minutesInHour)
			}
		}
		return ""
	}
	hint := ""
	switch before, after := nearest(-1), nearest(1); {
	case before != "" && after != "":
		hint = fmt.Sprintf("use %s or later, or %s or earlier", after, before)
	case after != "":
		hint = fmt.Sprintf("use %s or later", after)
	case before != "":
		hint = fmt.Sprintf("use %s or earlier", before)
	default:
		hint = "use another time" // unreachable: no place skips a whole day in these years
	}
	return &schema.FieldError{Code: diag.CodeScheduleTimeSkipped, Field: timeField,
		Summary: fmt.Sprintf("the clocks in %s go forward over %s on %s, so AWS would not start the schedule on that day", zone, clock, first),
		Hint:    hint}
}
