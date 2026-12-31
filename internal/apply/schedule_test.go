package apply

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// scheduleYAML is a schedule, whose connections are the lines of to.
func scheduleYAML(name, when string, to ...string) string {
	return "kind: schedule\nname: " + name + "\ndescription: d\n" + when + "\nconnections:\n  " + strings.Join(to, "\n  ") + "\n"
}

const (
	atHalfPast = "time: 03:30\ntime_zone: Pacific/Auckland"
	starts     = "nightly: [{}]"
	sends      = `jobs: [{ message: { task: sweep, due: "${due_at}" } }]`
)

func scheduleFiles(more map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/sweep.yaml": scheduleYAML("daily-sweep", atHalfPast, starts, sends),
		"rdk/nightly.yaml": behindAnAPI("nightly"), "rdk/jobs.yaml": queueYAML("jobs", "mail", "Job"), "rdk/mail.yaml": behindAnAPI("mail")}
	maps.Copy(files, more)
	return files
}

func TestASchedule(t *testing.T) {
	m := repoOf(t, scheduleFiles(map[string]string{
		"rdk/report.yaml": scheduleYAML("report", "every: 2 hours\nenabled: false", starts),
	}))
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	got := moduleInputs(t, m.ReadFile, "daily-sweep")
	for name, want := range map[string]any{
		"expression": "cron(30 3 * * ? *)", "time_zone": "Pacific/Auckland",
		"function_arns": map[string]any{"nightly": "${module.nightly.function_arn}"}, "queue_arns": map[string]any{"jobs": "${module.jobs.arn}"},
		"inputs": map[string]any{"nightly": `{"due_at":"<aws.scheduler.scheduled-time>","schedule":"daily-sweep"}`, "jobs": `{"due":"<aws.scheduler.scheduled-time>","task":"sweep"}`},
	} {
		if !reflect.DeepEqual(got[name], want) {
			t.Errorf("%s: %v", name, got[name])
		}
	}
	if got := moduleInputs(t, m.ReadFile, "report"); got["expression"] != "cron(0 0/2 * * ? *)" || fmt.Sprint(got["enabled"]) != "false" {
		t.Errorf("%v", got)
	}
	for name, wants := range map[string][]string{
		"handlers/nightly/daily_sweep_schedule.go":   {"func (h *Handler) DailySweep(ctx context.Context, run schedule.Run) error"},
		"handlers/nightly/report_schedule.go":        {"func (h *Handler) Report("},
		"handlers/nightly/handler.go":                {"a method for each of its schedules"},
		"rdk-managed/schedules/nightly/schedules.go": {`"daily-sweep": calls.DailySweep`, `"report":`},
		"rdk-managed/lambda/nightly/main.go":         {"schedules/nightly", "schedule.Start, schedule.Done"},
		"rdk-managed/schedule/schedule.go":           {"package schedule"},
	} {
		b, err := m.ReadFile(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s has no %s:\n%s", name, want, b)
			}
		}
	}
	// One for each schedule that starts a function directly, and none for what goes through the queue.
	var warned []string
	for _, w := range res.Warnings {
		if w.Code == diag.CodeScheduleStartsFunction {
			warned = append(warned, w.File+" "+w.Field+" "+w.Summary+". "+w.Hint)
		}
	}
	slices.Sort(warned)
	if len(warned) != 2 || warned[1] != `sweep.yaml connections.nightly "daily-sweep" starts the function "nightly" directly: a run that fails three times is lost. to keep it, connect the schedule to a queue, and the queue to the function` {
		t.Errorf("%q", warned)
	}
}

func TestMistakesWithASchedule(t *testing.T) {
	limited := strings.Replace(limitedMail("caller.role"), "name: mail", "name: nightly", 1)
	for name, tt := range map[string]struct {
		files                   map[string]string
		code, file, field, hint string
	}{
		"no such function":     {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, "nihgtly: [{}]"), "rdk/nightly.yaml": lambdaYAMLNamed("nightly")}, diag.CodeConnectionTargetUnknown, "sweep.yaml", "connections.nihgtly", `"nightly"`},
		"another kind":         {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, "photos: [{}]"), "rdk/photos.yaml": photosYAML, "rdk/nightly.yaml": lambdaYAMLNamed("nightly")}, diag.CodeConnectionTargetRefused, "sweep.yaml", "connections.photos", "remove the connection"},
		"nothing to start":     {map[string]string{"rdk/sweep.yaml": "kind: schedule\nname: sweep\ndescription: d\n" + atHalfPast + "\n", "rdk/nightly.yaml": lambdaYAMLNamed("nightly")}, diag.CodeConnectionMissing, "sweep.yaml", "connections", "lambda or queue"},
		"its own input":        {map[string]string{"rdk/nightly.yaml": behindAnAPI("nightly") + "input: { type: In }\n"}, diag.CodeScheduleFunctionTypes, "nightly.yaml", "input", "each schedule has a method that gets the time that the run was due"},
		"its own output":       {map[string]string{"rdk/nightly.yaml": behindAnAPI("nightly") + "output: { type: Out }\n"}, diag.CodeScheduleFunctionTypes, "nightly.yaml", "output", "remove output"},
		"a queue as well":      {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, "mail: [{}]"), "rdk/nightly.yaml": lambdaYAMLNamed("nightly")}, diag.CodeFunctionCallersMixed, "sweep.yaml", "connections.mail", `connect the schedule to the queue "jobs"`},
		"an API as well":       {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, "mail: [{}]"), "rdk/nightly.yaml": lambdaYAMLNamed("nightly"), "rdk/jobs.yaml": "kind: queue\nname: jobs\ndescription: d\n", "rdk/core.yaml": apiYAML, "api/openapi.yaml": apiText}, diag.CodeFunctionCallersMixed, "sweep.yaml", "connections.mail", "a function of its own"},
		"the same method":      {map[string]string{"rdk/more.yaml": scheduleYAML("daily--sweep", atHalfPast, starts)}, diag.CodeQueueMethodClash, "sweep.yaml", "name", "more than dashes"},
		"limits":               {map[string]string{"rdk/nightly.yaml": limited, "rdk/photos.yaml": photosYAML}, diag.CodeLimitsNotAccepted, "nightly.yaml", "limits", "remove limits"},
		"a setting":            {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, "nightly: [{ message: { a: 1 } }]")}, diag.CodeUnknownField, "sweep.yaml", "connections.nightly[0].message", ""},
		"a wrong message":      {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, starts, `jobs: [{ message: { a: "${now}" } }]`)}, diag.CodeScheduleMessage, "sweep.yaml", "connections.jobs[0].message.a", "${due_at}"},
		"two entries":          {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, starts, "jobs: [{ message: { a: 1 } }, { message: { a: 2 } }]")}, diag.CodeConnectionMultiple, "sweep.yaml", "connections.jobs", "keep one"},
		"a time with no colon": {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", "time: 330\ntime_zone: UTC", starts)}, diag.CodeFieldNotString, "sweep.yaml", "time", "03:30"},
		"a time of one digit":  {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", "time: 3:30\ntime_zone: UTC", starts)}, diag.CodeFieldBadFormat, "sweep.yaml", "time", "03:30"},
		"midnight at the end":  {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", "time: 24:00\ntime_zone: UTC", starts)}, diag.CodeFieldBadFormat, "sweep.yaml", "time", "03:30"},
		"a time that is not":   {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", "time: \"02:30\"\ntime_zone: Pacific/Auckland", starts)}, diag.CodeScheduleTimeSkipped, "sweep.yaml", "time", "use 03:00 or later"},
		"days with every":      {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", "every: 2 hours\ndays: [monday]", starts)}, diag.CodeFieldNeedsAnother, "sweep.yaml", "days", "time"},
		"no such day":          {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast+"\ndays: [mon]", starts)}, diag.CodeFieldNotInChoices, "sweep.yaml", "days[0]", ""},
		"the 29th":             {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast+"\ndays_of_month: [29]", starts)}, diag.CodeIntOutOfRange, "sweep.yaml", "days_of_month[0]", ""},
		"a name of 65": {map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/sweep.yaml": scheduleYAML(strings.Repeat("s", 48), atHalfPast, starts)},
			diag.CodeNameNotPossible, "sweep.yaml", "name", `"nightly"`},
	} {
		_, err := Run(repoOf(t, scheduleFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != tt.code || tt.file != "" && d.File != tt.file || tt.field != "" && d.Field != tt.field || !strings.Contains(d.Hint, tt.hint) {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// What becomes of the user's files when schedules come, go and get other names.
func TestHandlersOfSchedules(t *testing.T) {
	m := repoOf(t, map[string]string{"go.mod": goModText, "rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, starts), "rdk/nightly.yaml": behindAnAPI("nightly")})
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Fatalf("a new project: %+v", ds)
	}
	ds := again(t, m, map[string]string{"rdk/sweep.yaml": scheduleYAML("tidy", atHalfPast, starts)})
	wantOutdated(t, ds, "handlers/nightly/sweep_schedule.go", "never calls the method Sweep", "*_schedule.go")

	// Another function still has a schedule.
	ds = again(t, m, map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, "other: [{}]"), "rdk/other.yaml": behindAnAPI("other"),
		"rdk/nightly.yaml": behindAnAPI("nightly") + "input: { type: In }\noutput: { type: Out }\n"})
	wantOutdated(t, ds, "handlers/nightly/sweep_schedule.go", "never calls the method Sweep", "needs the method Handle")

	delete(m.Files(), "rdk/sweep.yaml")
	delete(m.Files(), "rdk/other.yaml")
	ds = again(t, m, nil)
	wantOutdated(t, ds, "handlers/nightly/sweep_schedule.go", "imports rdk-managed/schedule, which rdk does not generate any more", "needs the method Handle")

	// And a function that handled an event, and gets a schedule.
	m = repoOf(t, map[string]string{"go.mod": goModText, "rdk/nightly.yaml": behindAnAPI("nightly") + "input: { type: In }\noutput: { type: Out }\n"})
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Fatal(ds)
	}
	ds = again(t, m, map[string]string{"rdk/nightly.yaml": behindAnAPI("nightly"), "rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, starts)})
	wantOutdated(t, ds, "handlers/nightly/handler.go", "never calls the method Handle", "*_schedule.go")
}
