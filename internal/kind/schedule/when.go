package schedule

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	timeField        = "time"
	everyField       = "every"
	daysField        = "days"
	daysOfMonthField = "days_of_month"
	lastDay          = "last"
)

// weekDays are the values of days, in the order of Go's time.Weekday.
var weekDays = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

// everyPattern is a number and a unit.
var everyPattern = regexp.MustCompile(`^([1-9][0-9]*) (minute|hour)s?$`)

const (
	minutesInHour = 60
	hoursInDay    = 24
)

// checkWhen checks when a schedule runs.
func checkWhen(attrs map[string]any) *schema.FieldError {
	clock, hasTime := attrs[timeField].(string)
	every, hasEvery := attrs[everyField].(string)
	switch {
	case hasTime && hasEvery:
		return &schema.FieldError{Code: diag.CodeScheduleWhen, Field: everyField,
			Summary: fmt.Sprintf("it has both %q and %q, and a schedule has one of them", timeField, everyField),
			Hint:    "remove one: time is for a time of the day, and every for all day long"}
	case hasEvery:
		return checkEvery(every)
	case !hasTime:
		return &schema.FieldError{Code: diag.CodeScheduleWhen, Field: timeField,
			Summary: fmt.Sprintf("it does not say when it runs: it has neither %q nor %q", timeField, everyField),
			Hint:    `add time: "03:30" with time_zone: ` + oneZone + ", or every: 15 minutes"}
	}
	zone, ok := attrs[zoneField].(string)
	if !ok {
		return &schema.FieldError{Code: diag.CodeScheduleTimeZone, Field: zoneField,
			Summary: fmt.Sprintf("it has a %q, and no %q to say where it is that time", timeField, zoneField),
			Hint:    "add time_zone: " + oneZone + ", or the name of another place in the IANA time zone database, or UTC"}
	}
	if fe := checkZone(zone); fe != nil {
		return fe
	}
	if fe := checkDays(attrs); fe != nil {
		return fe
	}
	return checkSkipped(clock, zone, attrs)
}

func checkDays(attrs map[string]any) *schema.FieldError {
	of, ok := attrs[daysOfMonthField].([]any)
	if !ok {
		return nil
	}
	if _, both := attrs[daysField]; both {
		return &schema.FieldError{Code: diag.CodeScheduleWhen, Field: daysOfMonthField,
			Summary: fmt.Sprintf("it has both %q and %q, and AWS takes one of them", daysField, daysOfMonthField),
			Hint:    "keep one, or make two schedules"}
	}
	for i, d := range of {
		if first := slices.Index(of, d); first < i {
			return &schema.FieldError{Code: diag.CodeListDuplicate, Field: fmt.Sprintf("%s[%d]", daysOfMonthField, i),
				Summary: fmt.Sprintf("it repeats %v, already given as %s[%d]", d, daysOfMonthField, first), Hint: "remove the repeat"}
		}
	}
	// AWS documents L alone, and not in a list with numbers.
	if len(of) > 1 && slices.Contains(of, any(lastDay)) {
		return &schema.FieldError{Code: diag.CodeScheduleWhen, Field: daysOfMonthField,
			Summary: fmt.Sprintf("%q has last and numbers, and AWS does not take the two together", daysOfMonthField),
			Hint:    "make two schedules: one with [last], and one with the numbers"}
	}
	return nil
}

func checkEvery(every string) *schema.FieldError {
	wrong := func(summary, hint string) *schema.FieldError {
		return &schema.FieldError{Code: diag.CodeScheduleEvery, Field: everyField, Summary: fmt.Sprintf("%q is %q, %s", everyField, every, summary), Hint: hint}
	}
	const onceADay = `for once a day or less, write a time of the day: time: "03:30" and time_zone: ` + oneZone + ", with days or days_of_month for some days only"
	n, unit, ok := parseEvery(every)
	switch {
	case !ok && regexp.MustCompile(`(?i)day|week|month`).MatchString(every):
		return wrong("which is not a number of minutes or hours", onceADay)
	case !ok:
		return wrong("which is not a number of minutes or hours", "write a number and minutes or hours, such as 15 minutes or 2 hours")
	case unit == "hour" && n >= hoursInDay, unit == "minute" && n >= hoursInDay*minutesInHour:
		return wrong("which is a day or more", onceADay)
	case unit == "hour" && hoursInDay%n != 0:
		return wrong("which does not divide a day into equal parts, so the last wait of each day would be shorter", "use 1, 2, 3, 4, 6, 8 or 12 hours")
	case unit == "minute" && n > minutesInHour && n%minutesInHour == 0:
		return wrong("which is more than an hour", fmt.Sprintf("write it in hours: every: %d hours", n/minutesInHour))
	case unit == "minute" && minutesInHour%n != 0:
		return wrong("which does not divide an hour into equal parts, so the last wait of each hour would be shorter",
			"use 1, 2, 3, 4, 5, 6, 10, 12, 15, 20 or 30 minutes, or a number of hours")
	}
	return nil
}

// parseEvery reads the number and the unit, minute or hour.
func parseEvery(every string) (n int, unit string, ok bool) {
	m := everyPattern.FindStringSubmatch(every)
	if m == nil {
		return 0, "", false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil { // more than an int holds, which is a day or more
		n = hoursInDay * minutesInHour
	}
	return n, m[2], true
}

// expression is when the schedule runs as AWS has it, and in which time zone. attrs have been checked.
//
// AWS's form has minute, hour, day of the month, month, day of the week and year, and wants a ? for one
// of the two days: https://docs.aws.amazon.com/scheduler/latest/UserGuide/schedule-types.html
func expression(attrs map[string]any) (cron, zone string) {
	if every, ok := attrs[everyField].(string); ok {
		// Not rate(), which counts from when the schedule was made. In UTC, as no clock is changed there.
		n, unit, _ := parseEvery(every)
		switch {
		case unit == "minute" && n == 1:
			return "cron(* * * * ? *)", utc
		case unit == "minute" && n < minutesInHour:
			return fmt.Sprintf("cron(0/%d * * * ? *)", n), utc
		case unit == "minute", n == 1:
			return "cron(0 * * * ? *)", utc
		}
		return fmt.Sprintf("cron(0 0/%d * * ? *)", n), utc
	}
	clock, _ := attrs[timeField].(string)
	zone, _ = attrs[zoneField].(string)
	hour, minute := hourMinute(clock)
	ofMonth, ofWeek := "*", "?"
	if days, ok := attrs[daysField].([]string); ok {
		var names []string
		for i := range weekDays { // from Monday, as people read a week
			if d := weekDays[(i+1)%len(weekDays)]; slices.Contains(days, d) {
				names = append(names, strings.ToUpper(d[:3]))
			}
		}
		ofMonth, ofWeek = "?", strings.Join(names, ",")
	}
	if days, ok := attrs[daysOfMonthField].([]any); ok {
		var numbers []int
		for _, d := range days {
			if n, ok := d.(int); ok {
				numbers = append(numbers, n)
			}
		}
		slices.Sort(numbers)
		ofMonth = strings.Trim(strings.ReplaceAll(fmt.Sprint(numbers), " ", ","), "[]")
		if slices.Contains(days, any(lastDay)) {
			ofMonth = "L"
		}
	}
	return fmt.Sprintf("cron(%d %d %s * %s *)", minute, hour, ofMonth, ofWeek), zone
}

// hourMinute reads HH:MM, whose form the field's pattern has checked.
func hourMinute(clock string) (hour, minute int) {
	h, m, _ := strings.Cut(clock, ":")
	hour, _ = strconv.Atoi(h)
	minute, _ = strconv.Atoi(m)
	return hour, minute
}

// runsOn says whether a schedule with a time runs on a day.
func runsOn(attrs map[string]any, year int, month time.Month, day int) bool {
	if days, ok := attrs[daysField].([]string); ok {
		return slices.Contains(days, weekDays[time.Date(year, month, day, 12, 0, 0, 0, time.UTC).Weekday()])
	}
	if days, ok := attrs[daysOfMonthField].([]any); ok {
		isLast := time.Date(year, month, day+1, 12, 0, 0, 0, time.UTC).Month() != month
		return slices.Contains(days, any(day)) || isLast && slices.Contains(days, any(lastDay))
	}
	return true
}

// inWords is when the schedule runs, for people.
func inWords(attrs map[string]any) string {
	if every, ok := attrs[everyField].(string); ok {
		return "every " + every + ", from midnight UTC"
	}
	clock, _ := attrs[timeField].(string)
	zone, _ := attrs[zoneField].(string)
	on := "every day"
	if days, ok := attrs[daysField].([]string); ok {
		on = "on " + strings.Join(days, ", ")
	}
	if days, ok := attrs[daysOfMonthField].([]any); ok {
		var of []string
		for _, d := range days {
			of = append(of, fmt.Sprint(d))
		}
		on = "on day " + strings.Join(of, ", ") + " of the month"
		if slices.Contains(days, any(lastDay)) {
			on = "on the last day of the month"
		}
	}
	return fmt.Sprintf("%s at %s, %s", on, clock, zone)
}
