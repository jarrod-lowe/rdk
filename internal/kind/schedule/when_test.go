package schedule

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func at(clock, zone string, more ...any) map[string]any {
	out := map[string]any{"name": "sweep", "time": clock, "time_zone": zone}
	for i := 0; i < len(more); i += 2 {
		out[more[i].(string)] = more[i+1]
	}
	return out
}

func TestTheExpressionForAWS(t *testing.T) {
	const nz = "Pacific/Auckland"
	for _, tt := range []struct {
		attrs      map[string]any
		cron, zone string
	}{
		{at("03:30", nz), "cron(30 3 * * ? *)", nz},
		{at("00:00", "UTC"), "cron(0 0 * * ? *)", "UTC"},
		{at("23:05", nz, "days", []string{"thursday", "monday"}), "cron(5 23 ? * MON,THU *)", nz},
		{at("03:30", nz, "days_of_month", []any{15, 1}), "cron(30 3 1,15 * ? *)", nz},
		{at("03:30", nz, "days_of_month", []any{"last"}), "cron(30 3 L * ? *)", nz},
		// In UTC and counted from midnight, whatever the clocks do. rate() would count from the deployment.
		{map[string]any{"every": "15 minutes"}, "cron(0/15 * * * ? *)", "UTC"},
		{map[string]any{"every": "1 minute"}, "cron(* * * * ? *)", "UTC"},
		{map[string]any{"every": "60 minutes"}, "cron(0 * * * ? *)", "UTC"},
		{map[string]any{"every": "1 hour"}, "cron(0 * * * ? *)", "UTC"},
		{map[string]any{"every": "2 hours"}, "cron(0 0/2 * * ? *)", "UTC"},
		{map[string]any{"every": "12 hours"}, "cron(0 0/12 * * ? *)", "UTC"},
	} {
		if fe := checkWhen(tt.attrs); fe != nil {
			t.Errorf("%v: %+v", tt.attrs, fe)
		}
		if cron, zone := expression(tt.attrs); cron != tt.cron || zone != tt.zone {
			t.Errorf("%v: %s in %s, want %s in %s", tt.attrs, cron, zone, tt.cron, tt.zone)
		}
	}
}

func TestWhatIsRefusedOfWhen(t *testing.T) {
	const nz = "Pacific/Auckland"
	every := func(s string) map[string]any { return map[string]any{"every": s} }
	for name, tt := range map[string]struct {
		attrs             map[string]any
		code, field, says string
	}{
		"neither":                  {map[string]any{}, diag.CodeScheduleWhen, "time", "every"},
		"both":                     {at("03:30", nz, "every", "2 hours"), diag.CodeScheduleWhen, "every", "remove one"},
		"no time zone":             {map[string]any{"time": "03:30"}, diag.CodeScheduleTimeZone, "time_zone", "Pacific/Auckland"},
		"both sorts of days":       {at("03:30", nz, "days", []string{"monday"}, "days_of_month", []any{1}), diag.CodeScheduleWhen, "days_of_month", "days"},
		"last and numbers":         {at("03:30", nz, "days_of_month", []any{1, "last"}), diag.CodeScheduleWhen, "days_of_month", "two schedules"},
		"a day twice":              {at("03:30", nz, "days_of_month", []any{1, 2, 1}), diag.CodeListDuplicate, "days_of_month[2]", "1"},
		"last twice":               {at("03:30", nz, "days_of_month", []any{"last", "last"}), diag.CodeListDuplicate, "days_of_month[1]", "last"},
		"7 minutes":                {every("7 minutes"), diag.CodeScheduleEvery, "every", "1, 2, 3, 4, 5, 6, 10, 12, 15, 20 or 30"},
		"90 minutes":               {every("90 minutes"), diag.CodeScheduleEvery, "every", "hours"},
		"120 minutes":              {every("120 minutes"), diag.CodeScheduleEvery, "every", "2 hours"},
		"5 hours":                  {every("5 hours"), diag.CodeScheduleEvery, "every", "1, 2, 3, 4, 6, 8 or 12"},
		"24 hours":                 {every("24 hours"), diag.CodeScheduleEvery, "every", "time"},
		"1440 minutes":             {every("1440 minutes"), diag.CodeScheduleEvery, "every", "time"},
		"more than a number holds": {every("99999999999999999999 hours"), diag.CodeScheduleEvery, "every", "time"},
		"none":                     {every("0 minutes"), diag.CodeScheduleEvery, "every", "15 minutes"},
		"days":                     {every("1 day"), diag.CodeScheduleEvery, "every", "time"},
		"seconds":                  {every("30 seconds"), diag.CodeScheduleEvery, "every", "15 minutes"},
		"no unit":                  {every("15"), diag.CodeScheduleEvery, "every", "15 minutes"},
	} {
		fe := checkWhen(tt.attrs)
		if fe == nil {
			t.Errorf("%s: allowed", name)
			continue
		}
		if fe.Code != tt.code || fe.Field != tt.field || !strings.Contains(fe.Summary+" "+fe.Hint, tt.says) {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

func TestTimeZones(t *testing.T) {
	for _, zone := range []string{"UTC", "Pacific/Auckland", "Australia/Lord_Howe", "America/Argentina/Buenos_Aires", "Europe/London", "Atlantic/Reykjavik"} {
		if fe := checkZone(zone); fe != nil {
			t.Errorf("%s: %+v", zone, fe)
		}
	}
	for zone, says := range map[string]string{
		"Pacific/Aukland":           `"Pacific/Auckland"`,
		"pacific/auckland":          `"Pacific/Auckland"`,
		"Auckland":                  `"Pacific/Auckland"`,
		"new york":                  `"America/New_York"`,
		"+13:00":                    "summer time",
		"GMT+12":                    "summer time",
		"UTC+13":                    "summer time",
		"Etc/GMT+12":                "summer time",
		"EST":                       "summer time",
		"NZ":                        "Pacific/Auckland",
		"US/Pacific":                "Pacific/Auckland",
		"Etc/UTC":                   `"UTC"`,
		"GMT":                       `"UTC"`,
		"utc":                       `"UTC"`,
		"Local":                     "Pacific/Auckland",
		"":                          "Pacific/Auckland",
		"../../../../etc/localtime": "Pacific/Auckland",
		"Pacific/":                  "Pacific/Auckland",
		"Pacific":                   "Pacific/Auckland",
	} {
		fe := checkZone(zone)
		if fe == nil {
			t.Errorf("%q is allowed", zone)
			continue
		}
		if fe.Code != diag.CodeScheduleTimeZone || fe.Field != "time_zone" || !strings.Contains(fe.Summary+" "+fe.Hint, says) {
			t.Errorf("%q: %+v", zone, fe)
		}
	}
	for _, zone := range zoneNames() {
		if _, err := location(zone); err != nil {
			t.Errorf("%s: %v", zone, err)
		}
		if len(zone) > 50 {
			t.Errorf("%s is longer than AWS takes", zone)
		}
	}
	if !slices.IsSorted(zoneNames()) || len(zoneNames()) < 400 {
		t.Errorf("%d names", len(zoneNames()))
	}
}

// What a machine knows of time zones, or a person sets, changes nothing: time.LoadLocation would take
// either of them before Go's own copy.
func TestTheMachinesTimeZonesDoNotMatter(t *testing.T) {
	r, err := zip.NewReader(bytes.NewReader(zoneData), int64(len(zoneData)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := r.Open("UTC")
	if err != nil {
		t.Fatal(err)
	}
	var utc bytes.Buffer
	if _, err := utc.ReadFrom(f); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "Pacific"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Pacific", "Auckland"), utc.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZONEINFO", dir)
	if fe := checkWhen(at("02:30", "Pacific/Auckland")); fe == nil || fe.Code != diag.CodeScheduleTimeSkipped {
		t.Errorf("the machine's time zones were used: %+v", fe)
	}
}

func TestATimeThatTheClocksSkip(t *testing.T) {
	const nz = "Pacific/Auckland"
	for name, tt := range map[string]struct {
		attrs map[string]any
		says  []string // nothing if it is fine
	}{
		"Auckland, every day":               {at("02:30", nz), []string{"2027-09-26", "01:59", "03:00"}},
		"Auckland, the start":               {at("02:00", nz), []string{"2027-09-26", "01:59", "03:00"}},
		"Auckland, the end":                 {at("02:59", nz), []string{"2027-09-26", "01:59", "03:00"}},
		"Auckland, before":                  {at("01:59", nz), nil},
		"Auckland, after":                   {at("03:00", nz), nil},
		"Auckland, Mondays":                 {at("02:30", nz, "days", []string{"monday"}), nil},
		"Auckland, Sundays":                 {at("02:30", nz, "days", []string{"sunday"}), []string{"2027-09-26", "01:59", "03:00"}},
		"Auckland, the first":               {at("02:30", nz, "days_of_month", []any{1}), nil},
		"Auckland, the 23rd":                {at("02:30", nz, "days_of_month", []any{23}), nil},
		"Auckland, the 26th":                {at("02:30", nz, "days_of_month", []any{24, 26}), []string{"2027-09-26"}},
		"Auckland, the 28th":                {at("02:30", nz, "days_of_month", []any{28}), []string{"2031-09-28"}},
		"Auckland, the last day":            {at("02:30", nz, "days_of_month", []any{"last"}), []string{"2029-09-30"}},
		"Santiago, midnight":                {at("00:00", "America/Santiago"), []string{"2027-09-05", "23:59", "01:00"}},
		"Santiago, midnight on Sundays":     {at("00:00", "America/Santiago", "days", []string{"sunday"}), []string{"2027-09-05", "01:00"}},
		"Santiago, midnight on Mondays":     {at("00:00", "America/Santiago", "days", []string{"monday"}), nil},
		"Lord Howe, half an hour":           {at("02:15", "Australia/Lord_Howe"), []string{"2027-10-03", "01:59", "02:30"}},
		"Lord Howe, after":                  {at("02:30", "Australia/Lord_Howe"), nil},
		"Brisbane, which has no such thing": {at("02:30", "Australia/Brisbane"), nil},
		"UTC":                               {at("02:30", "UTC"), nil},
		// It is there twice in April, and AWS runs it once.
		"Auckland, twice": {at("02:30", nz, "days_of_month", []any{4}), nil},
	} {
		fe := checkWhen(tt.attrs)
		if len(tt.says) == 0 {
			if fe != nil {
				t.Errorf("%s: %+v", name, fe)
			}
			continue
		}
		if fe == nil {
			t.Errorf("%s: allowed", name)
			continue
		}
		if fe.Code != diag.CodeScheduleTimeSkipped || fe.Field != "time" {
			t.Errorf("%s: %+v", name, fe)
		}
		for _, want := range tt.says {
			if !strings.Contains(fe.Summary+" "+fe.Hint, want) {
				t.Errorf("%s: want %s in %+v", name, want, fe)
			}
		}
	}
	// 23:59 is on the day before, so for a schedule of Sundays it is no advice.
	if fe := checkWhen(at("00:00", "America/Santiago", "days", []string{"sunday"})); fe != nil && strings.Contains(fe.Hint, "23:59") {
		t.Errorf("%+v", fe)
	}
}
