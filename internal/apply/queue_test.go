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
