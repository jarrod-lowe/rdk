package apply

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func queueYAML(name, function, message string) string {
	return "kind: queue\nname: " + name + "\ndescription: d\nfunction: " + function + "\nmessage: { type: " + message + " }\n"
}

func queueFiles(more map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/jobs.yaml": queueYAML("jobs", "mail", "Job"), "rdk/mail.yaml": behindAnAPI("mail")}
	maps.Copy(files, more)
	return files
}

func TestAQueue(t *testing.T) {
	m := repoOf(t, queueFiles(map[string]string{
		"rdk/more-jobs.yaml": queueYAML("more-jobs", "mail", "Job"), // the same type for both
		"rdk/alone.yaml":     "kind: queue\nname: alone\ndescription: d\n",
		"rdk/sender.yaml":    lambdaYAMLNamed("sender") + "connections: { alone: [{}] }\n",
	}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "mail")["callers"]); got != "map[jobs:${module.jobs.for_function} more-jobs:${module.more-jobs.for_function}]" {
		t.Error(got)
	}
	if got := moduleInputs(t, m.ReadFile, "alone"); got["function_arn"] != nil || got["retry"] != nil {
		t.Errorf("a queue without a function has %v", got)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "sender")); !strings.Contains(got, "ALONE_QUEUE_URL:${module.alone.url}") || !strings.Contains(got, "sqs:SendMessage") {
		t.Error(got)
	}
	for name, wants := range map[string][]string{
		"handlers/mail/jobs_queue.go":       {"func (h *Handler) Jobs(ctx context.Context, m queue.Message[Job]) error"},
		"handlers/mail/more_jobs_queue.go":  {"func (h *Handler) MoreJobs("},
		"handlers/mail/job_type.go":         {"type Job struct{}"},
		"rdk-managed/queues/mail/queues.go": {`"jobs":`, `"more-jobs":`},
		"rdk-managed/lambda/mail/main.go":   {"queues"},
		"rdk-managed/queue/queue.go":        {"package queue"},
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
}

func TestMistakesWithAQueue(t *testing.T) {
	for name, tt := range map[string]struct {
		files                   map[string]string
		code, file, field, hint string
	}{
		"no such function":  {map[string]string{"rdk/jobs.yaml": queueYAML("jobs", "mial", "Job")}, diag.CodeQueueFunctionUnknown, "jobs.yaml", "function", `"mail"`},
		"another kind":      {map[string]string{"rdk/mail.yaml": "kind: s3-bucket\nname: mail\ndescription: d\n"}, diag.CodeQueueFunctionUnknown, "jobs.yaml", "function", "kind: lambda"},
		"its own input":     {map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "input: { type: In }\n"}, diag.CodeQueueFunctionTypes, "mail.yaml", "input", "remove input"},
		"its own output":    {map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "output: { type: Out }\n"}, diag.CodeQueueFunctionTypes, "mail.yaml", "output", "remove output"},
		"an API as well":    {map[string]string{"rdk/core.yaml": apiYAML, "api/openapi.yaml": apiText}, diag.CodeFunctionCallersMixed, "", "", "a function of its own"},
		"the same method":   {map[string]string{"rdk/job-s.yaml": queueYAML("job-s", "mail", "Job"), "rdk/jobs.yaml": queueYAML("job--s", "mail", "Job")}, diag.CodeQueueMethodClash, "", "name", "more than dashes"},
		"types in one file": {map[string]string{"rdk/more.yaml": queueYAML("more", "mail", "JOB")}, diag.CodeBadTypeRef, "more.yaml", "message", "one type for both"},
		"a token's limit":   {map[string]string{"rdk/photos.yaml": photosYAML, "rdk/mail.yaml": limitedMail("caller.role")}, diag.CodeLimitInputMismatch, "mail.yaml", "limits.own.values.user.from", "input."},
		"a clash of names":  {map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/aside.yaml": queueYAML("jobs-set-aside", "mail", "Job")}, diag.CodeNameClash, "", "", ""},
	} {
		_, err := Run(repoOf(t, queueFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != tt.code || tt.file != "" && d.File != tt.file || tt.field != "" && d.Field != tt.field || !strings.Contains(d.Hint, tt.hint) || d.Hint == "" {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// The alarm for a message that waits must not go off for one that only takes some tries: it has
// to be later than the first two waits and three runs of the function.
func TestAnAlarmThatIsTooSoon(t *testing.T) {
	envs := map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/prod.yaml": envYAML("prod", "prod", "prod")}
	timeout := func(seconds string) string { return behindAnAPI("mail") + "timeout_seconds: " + seconds + "\n" }
	queues := func(text string) string { return "kind: policy/queue\nname: queues\ndescription: d\n" + text }
	for name, tt := range map[string]struct {
		files      map[string]string
		says, hint []string // none: it is right
	}{
		"the default policy, and a quick function": {nil, nil, nil},
		"just in time":        {map[string]string{"rdk/mail.yaml": timeout("179")}, nil, nil},
		"one second too slow": {map[string]string{"rdk/mail.yaml": timeout("180")}, []string{`"jobs"`, "15 minutes (rdk's own default)", "900 seconds", "waits of 60 and 300 seconds (rdk's own default)", `180 seconds each (the timeout_seconds of "mail", from rdk/mail.yaml)`, "types dev and prod"}, []string{"oldest_minutes to 16 or more", "alarm_policy", "waits_seconds", "timeout_seconds"}},
		"other waits":         {map[string]string{"rdk/queues.yaml": queues("retries:\n  slow: { waits_seconds: { default: [60], prod: [600, 600, 5] } }\ndefaults:\n  retry: { default: slow }\n")}, []string{"waits of 600 and 600 seconds", `retry "slow" in rdk/queues.yaml, by a default`, "1230 seconds", "type prod"}, []string{"to 21 or more"}},
		"one wait":            {map[string]string{"rdk/queues.yaml": queues("retries:\n  slow: { waits_seconds: { default: [900] } }\ndefaults:\n  retry: { default: slow }\n")}, []string{"a wait of 900 seconds", "2 tries"}, []string{"to 16 or more"}},
		"no waits": {map[string]string{"rdk/mail.yaml": timeout("900"), "rdk/queues.yaml": queues("retries:\n  once: { waits_seconds: { default: [] } }\ndefaults:\n  retry: { default: once }\n")},
			[]string{"one try of 900 seconds", "900 seconds"}, []string{"to 16 or more"}},
		"a policy that is longer": {map[string]string{"rdk/mail.yaml": timeout("180"), "rdk/queues.yaml": queues("alarms:\n  relaxed: { oldest_minutes: { default: 16 } }\ndefaults:\n  alarm: { default: relaxed }\n")}, nil, nil},
		"a policy that is shorter, in one type": {map[string]string{"rdk/queues.yaml": queues("alarms:\n  strict: { oldest_minutes: { default: 15, prod: 5 } }\n"), "rdk/jobs.yaml": queueYAML("jobs", "mail", "Job") + "alarm_policy: strict\n"},
			[]string{`5 minutes (alarm "strict" in rdk/queues.yaml)`, "390 seconds", "type prod"}, []string{"to 7 or more"}},
	} {
		t.Run(name, func(t *testing.T) {
			files := queueFiles(envs)
			maps.Copy(files, tt.files)
			_, err := Run(repoOf(t, files), "v")
			if tt.says == nil {
				if err != nil {
					t.Error(err)
				}
				return
			}
			var d *diag.Error
			if !errors.As(err, &d) || d.Code != diag.CodeAlarmTooSoon || d.File != "jobs.yaml" || d.Field != "alarm_policy" {
				t.Fatalf("%+v", err)
			}
			for _, want := range tt.says {
				if !strings.Contains(d.Summary, want) {
					t.Errorf("no %q in %s", want, d.Summary)
				}
			}
			for _, want := range tt.hint {
				if !strings.Contains(d.Hint, want) {
					t.Errorf("no %q in %s", want, d.Hint)
				}
			}
		})
	}
	// While there are no environments, it is for each type that there can be.
	files := queueFiles(map[string]string{"rdk/mail.yaml": timeout("180")})
	_, err := Run(repoOf(t, files), "v")
	wantCodes(t, err, diag.CodeAlarmTooSoon)
	// Without a function there is no alarm, and with it alone no policy for one.
	files["rdk/jobs.yaml"] = "kind: queue\nname: jobs\ndescription: d\nalarm_policy: relaxed\n"
	_, err = Run(repoOf(t, files), "v")
	wantCodes(t, err, diag.CodeFieldNeedsAnother)
}

// What becomes of the user's files when queues come, go and get other names. rdk changes none
// of them, and says what is left to do.
func TestHandlersOfQueues(t *testing.T) {
	m := repoOf(t, queueFiles(nil))
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Fatalf("a new project: %+v", ds)
	}

	// A second queue gets a method of its own, and nothing is wrong.
	if ds := again(t, m, map[string]string{"rdk/more.yaml": queueYAML("more", "mail", "Job")}); len(ds) > 0 {
		t.Fatalf("with another queue: %+v", ds)
	}
	if _, err := m.ReadFile("handlers/mail/more_queue.go"); err != nil {
		t.Error(err)
	}

	// Another name: a new file with a new method, and the old one is never called.
	ds := again(t, m, map[string]string{"rdk/more.yaml": queueYAML("extra", "mail", "Job")})
	wantOutdated(t, ds, "handlers/mail/more_queue.go", "never calls the method More", "move the code to the method in its new file")
	if _, err := m.ReadFile("handlers/mail/extra_queue.go"); err != nil || len(ds) != 1 {
		t.Errorf("%v, %+v", err, ds)
	}

	// A function that a queue names first and an event's type later, while another function
	// still has a queue.
	ds = again(t, m, map[string]string{"rdk/jobs.yaml": queueYAML("jobs", "other", "Job"), "rdk/more.yaml": queueYAML("more", "other", "Job"),
		"rdk/other.yaml": behindAnAPI("other"), "rdk/mail.yaml": behindAnAPI("mail") + "input: { type: In }\noutput: { type: Out }\n"})
	wantOutdated(t, ds, "handlers/mail/jobs_queue.go", "never calls the method Jobs", "needs the method Handle")

	// And when no function has one.
	delete(m.Files(), "rdk/jobs.yaml")
	delete(m.Files(), "rdk/more.yaml")
	delete(m.Files(), "rdk/other.yaml")
	ds = again(t, m, nil)
	wantOutdated(t, ds, "handlers/mail/jobs_queue.go", "imports rdk-managed/queue, which rdk does not generate any more", "needs the method Handle")
}

// A function that handled an event of its own, and gets a queue.
func TestAHandleThatAQueueReplaces(t *testing.T) {
	m := repoOf(t, map[string]string{"go.mod": goModText, "rdk/mail.yaml": behindAnAPI("mail") + "input: { type: In }\noutput: { type: Out }\n"})
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Fatal(ds)
	}
	ds := again(t, m, map[string]string{"rdk/mail.yaml": behindAnAPI("mail"), "rdk/jobs.yaml": queueYAML("jobs", "mail", "Job")})
	wantOutdated(t, ds, "handlers/mail/handler.go", "never calls the method Handle", "*_queue.go")
}
