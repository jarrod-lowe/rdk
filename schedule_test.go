package main

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// scheduleProject has two schedules that start one function.
var scheduleProject = map[string]string{
	"go.mod":           "module example.com/timed\n\ngo 1.26\n",
	"rdk/config.yaml":  "kind: config\nname: demo\n",
	"rdk/sweep.yaml":   "kind: schedule\nname: daily-sweep\ndescription: d\ntime: \"03:30\"\ntime_zone: Pacific/Auckland\nconnections: { nightly: [{}] }\n",
	"rdk/poll.yaml":    "kind: schedule\nname: poll\ndescription: d\nevery: 15 minutes\nconnections: { nightly: [{}] }\n",
	"rdk/nightly.yaml": "kind: lambda\nname: nightly\ndescription: d\n",
}

// A whole project with schedules, from its definitions to a function that Lambda has started and that gets
// what AWS sends. The user writes the methods and nothing else. An error and a panic have to reach Lambda as
// an error: only then does it try again, and does the function's alarm count it.
func TestSchedulesEndToEnd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the launcher is for Linux")
	}
	work := t.TempDir()
	writeFiles(t, work, scheduleProject)
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	defs, _, err := parse.Dir(store, apply.DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	get := []string{"get"}
	for _, r := range generate.GoRequires(defs) {
		get = append(get, r.Path+"@"+r.Version)
	}
	mustGo(t, work, nil, get...)
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...") // with the handlers as rdk seeds them
	writeFiles(t, work, map[string]string{
		"handlers/nightly/daily_sweep_schedule.go": `package nightly

import (
	"context"
	"errors"
	"time"

	"example.com/timed/rdk-managed/schedule"
)

func (h *Handler) DailySweep(_ context.Context, run schedule.Run) error {
	switch run.DueAt {
	case time.Date(2027, 1, 1, 14, 30, 0, 0, time.UTC):
		return nil
	case time.Date(2027, 1, 2, 14, 30, 0, 0, time.UTC):
		return errors.New("no luck")
	}
	panic("oh no")
}
`,
	})
	mustGo(t, work, nil, "test", "-race", "./...")
	mustGo(t, work, nil, "run", "./rdk-managed/build")

	bin := t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/lambda/nightly")
	run := func(schedule, due string) string {
		return `{"due_at":"` + due + `","schedule":"` + schedule + `"}`
	}
	answers, _ := runFunctionRaw(t, bin, "", nil,
		run("daily-sweep", "2027-01-01T14:30:00Z"),
		run("daily-sweep", "2027-01-02T14:30:00Z"),
		run("poll", "2027-01-02T14:30:00Z"), // as rdk seeds it
		run("gone", "2027-01-02T14:30:00Z"),
		run("poll", ""),
		`{"Records":[]}`,
		run("daily-sweep", "2027-01-03T14:30:00Z")) // it panics, and so is the last
	for i, want := range []string{"invocation/r/response {}", "no luck", "not implemented", `no method for the schedule \"gone\"`, "parsing time", "names no schedule", "oh no"} {
		if !strings.Contains(answers[i], want) || i > 0 && !strings.HasPrefix(answers[i], "invocation/r/error ") {
			t.Errorf("answer %d is %s, want %s", i, answers[i], want)
		}
	}
}
