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
	return queueWith(name, function, "message: { type: "+message+" }")
}

// queueWith is a queue whose connection to the function has these settings.
func queueWith(name, function string, settings ...string) string {
	return "kind: queue\nname: " + name + "\ndescription: d\nconnections:\n  " + function + ":\n    - " + strings.Join(settings, "\n      ") + "\n"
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
		"no such function":  {map[string]string{"rdk/jobs.yaml": queueYAML("jobs", "mial", "Job")}, diag.CodeConnectionTargetUnknown, "jobs.yaml", "connections.mial", `"mail"`},
		"another kind":      {map[string]string{"rdk/mail.yaml": "kind: s3-bucket\nname: mail\ndescription: d\n"}, diag.CodeConnectionTargetRefused, "jobs.yaml", "connections.mail", "remove the connection"},
		"its own input":     {map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "input: { type: In }\n"}, diag.CodeQueueFunctionTypes, "mail.yaml", "input", "remove input"},
		"its own output":    {map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "output: { type: Out }\n"}, diag.CodeQueueFunctionTypes, "mail.yaml", "output", "remove output"},
		"an API as well":    {map[string]string{"rdk/core.yaml": apiYAML, "api/openapi.yaml": apiText}, diag.CodeFunctionCallersMixed, "", "", "a function of its own"},
		"the same method":   {map[string]string{"rdk/job-s.yaml": queueYAML("job-s", "mail", "Job"), "rdk/jobs.yaml": queueYAML("job--s", "mail", "Job")}, diag.CodeQueueMethodClash, "", "name", "more than dashes"},
		"types in one file": {map[string]string{"rdk/more.yaml": queueYAML("more", "mail", "JOB")}, diag.CodeBadTypeRef, "more.yaml", "connections.mail[0].message", "one type for both"},
		"a token's limit":   {map[string]string{"rdk/photos.yaml": photosYAML, "rdk/mail.yaml": limitedMail("caller.role")}, diag.CodeLimitInputMismatch, "mail.yaml", "limits.own.values.user.from", "input."},
		"no message":        {map[string]string{"rdk/jobs.yaml": queueWith("jobs", "mail", "max_concurrent: 3")}, diag.CodeMissingField, "jobs.yaml", "connections.mail[0].message", "type: IndexJob"},
		"rdk's own type":    {map[string]string{"rdk/jobs.yaml": queueYAML("jobs", "mail", "Handler")}, diag.CodeBadTypeRef, "jobs.yaml", "connections.mail[0].message", "rename the type"},
		"two entries":       {map[string]string{"rdk/jobs.yaml": queueWith("jobs", "mail", "message: { type: Job }\n    - message: { type: More }")}, diag.CodeConnectionMultiple, "jobs.yaml", "connections.mail", "keep one"},
		"two functions":     {map[string]string{"rdk/jobs.yaml": queueYAML("jobs", "mail", "Job") + "  other: [{ message: { type: Job } }]\n", "rdk/other.yaml": behindAnAPI("other")}, diag.CodeQueueFunctionsSeveral, "jobs.yaml", "connections.other", "a queue of its own"},
		"no such policy":    {map[string]string{"rdk/jobs.yaml": queueWith("jobs", "mail", "message: { type: Job }", "retry_policy: patient")}, diag.CodePolicyEntryUnknown, "jobs.yaml", "connections.mail[0].retry_policy", "kind: policy/queue"},
		"itself":            {map[string]string{"rdk/jobs.yaml": queueYAML("jobs", "jobs", "Job")}, diag.CodeConnectionSelf, "jobs.yaml", "connections.jobs", "a different resource"},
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
	settle := "delays:\n  settle: { delay_seconds: { default: 0, prod: 120 } }\ndefaults:\n  delay: { default: settle }\n"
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
		"a policy that is shorter, in one type": {map[string]string{"rdk/queues.yaml": queues("alarms:\n  strict: { oldest_minutes: { default: 15, prod: 5 } }\n"), "rdk/jobs.yaml": queueWith("jobs", "mail", "message: { type: Job }", "alarm_policy: strict")},
			[]string{`5 minutes (alarm "strict" in rdk/queues.yaml)`, "390 seconds", "type prod"}, []string{"to 7 or more"}},
		"just in time after a delay": {map[string]string{"rdk/mail.yaml": timeout("139"), "rdk/queues.yaml": queues(settle)}, nil, nil},
		"one second too slow after a delay": {map[string]string{"rdk/mail.yaml": timeout("140"), "rdk/queues.yaml": queues(settle)},
			[]string{"900 seconds: a delay of 120 seconds (delay \"settle\" in rdk/queues.yaml, by a default), and waits of 60 and 300 seconds", "type prod"}, []string{"to 16 or more", "or lower the delay_seconds, the waits_seconds, or the function's timeout_seconds"}},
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
			if !errors.As(err, &d) || d.Code != diag.CodeAlarmTooSoon || d.File != "jobs.yaml" || d.Field != "connections.mail[0].alarm_policy" {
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
}

// A delay is the queue's own, so a queue without a function can have one (DD-72).
func TestAQueueWithADelay(t *testing.T) {
	policy := func(seconds string) string {
		return "kind: policy/queue\nname: queues\ndescription: d\ndelays:\n  settle: { delay_seconds: { default: " + seconds + " } }\n"
	}
	alone := "kind: queue\nname: alone\ndescription: d\ndelay_policy: settle\n"
	m := repoOf(t, queueFiles(map[string]string{"rdk/alone.yaml": alone, "rdk/queues.yaml": policy("900")}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "alone")["delay"]); got != "map[delay_seconds:900]" {
		t.Error(got)
	}
	if got := moduleInputs(t, m.ReadFile, "jobs")["delay"]; got != nil {
		t.Errorf("a queue that asks for no delay has %v", got)
	}
	for name, tt := range map[string]struct {
		files       map[string]string
		code, field string
	}{
		"no such delay":     {map[string]string{"rdk/alone.yaml": alone}, diag.CodePolicyEntryUnknown, "delay_policy"},
		"over 15 minutes":   {map[string]string{"rdk/queues.yaml": policy("901")}, diag.CodeIntOutOfRange, "delays.settle.delay_seconds.default"},
		"less than nothing": {map[string]string{"rdk/queues.yaml": policy("-1")}, diag.CodeIntOutOfRange, "delays.settle.delay_seconds.default"},
	} {
		_, err := Run(repoOf(t, queueFiles(tt.files)), "v")
		if ds := diagsOf(err); len(ds) != 1 || ds[0].Code != tt.code || ds[0].Field != tt.field {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// One mistake in a connection is one message: the function's definition is right as it is, and must
// not be said to lack an input.
func TestAMistakeInAConnectionIsNotTheFunctions(t *testing.T) {
	for name, jobs := range map[string]string{
		"no message":     queueWith("jobs", "mail", "max_concurrent: 3"),
		"no such field":  queueWith("jobs", "mail", "message: { type: Job }", "retry: patient"),
		"rdk's own type": queueYAML("jobs", "mail", "Handler"),
	} {
		_, err := Run(repoOf(t, queueFiles(map[string]string{"rdk/jobs.yaml": jobs})), "v")
		if ds := diagsOf(err); len(ds) != 1 || ds[0].File != "jobs.yaml" {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// What a queue had at the top level before DD-71 is refused, and the hint has the same settings where
// they belong now. Every queue is told in one run.
func TestTheOldFormOfAQueue(t *testing.T) {
	old := "kind: queue\nname: jobs\ndescription: d\nfunction: mail\nmessage: { type: Job }\nretry_policy: patient\nmax_concurrent: 7\n"
	_, err := Run(repoOf(t, queueFiles(map[string]string{"rdk/jobs.yaml": old, "rdk/more.yaml": strings.Replace(old, "name: jobs", "name: more", 1)})), "v")
	ds := diagsOf(err)
	if len(ds) != 2 || ds[0].File != "jobs.yaml" || ds[1].File != "more.yaml" {
		t.Fatalf("%+v", err)
	}
	want := "write them in the connection to the function:\n  connections:\n    mail:\n      - message: { type: Job }\n        retry_policy: patient\n        max_concurrent: 7"
	if d := ds[0]; d.Code != diag.CodeFieldMoved || d.Field != "function" || !strings.Contains(d.Summary, "function, message, retry_policy and max_concurrent") || d.Hint != want {
		t.Errorf("%+v", d)
	}
	// What the hint shows is right.
	files := queueFiles(map[string]string{"rdk/jobs.yaml": "kind: queue\nname: jobs\ndescription: d\n" + strings.ReplaceAll(strings.SplitN(want, "\n", 2)[1], "\n  ", "\n")[2:] + "\n",
		"rdk/queues.yaml": "kind: policy/queue\nname: queues\ndescription: d\nretries: { patient: { waits_seconds: { default: [60] } } }\n"})
	m := repoOf(t, files)
	if _, err := Run(m, "v"); err != nil {
		t.Fatalf("%v\n%s", err, files["rdk/jobs.yaml"])
	}
	if got := moduleInputs(t, m.ReadFile, "jobs"); fmt.Sprintf("%v %v %v", got["max_concurrent"], got["retry"], got["function_arn"]) != "7 map[waits_seconds:[60]] ${module.mail.function_arn}" {
		t.Errorf("%v", got)
	}
}

// A function can put work back in the queue that calls it. That is a loop of connections and none of
// values, so nothing here refuses it. TestTerraformValidate shows the same of Terraform, with the golden
// project "queue", whose function sender is one.
func TestAFunctionThatSendsToItsOwnQueue(t *testing.T) {
	m := repoOf(t, queueFiles(map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "connections: { jobs: [{ profile: send }] }\n"}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "mail")); !strings.Contains(got, "JOBS_QUEUE_URL:${module.jobs.url}") || !strings.Contains(got, "${module.jobs.for_function}") {
		t.Error(got)
	}
	// All of the function that the queue itself needs is its timeout, which depends on nothing.
	if got := moduleInputs(t, m.ReadFile, "jobs"); got["function_timeout_seconds"] != "${module.mail.timeout_seconds}" {
		t.Errorf("%v", got)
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
