package apply

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitsource"
)

const mailerURL = "https://github.com/acme/mailer"

func sourceYAML(name string) string {
	return "kind: external-schemas\nname: " + name + "\ndescription: d\nrepository: " + mailerURL + "\nversion: v1.0.0\n"
}

// fetched is the copies of a source, as rdk fetch writes them.
func fetched(name string, files map[string]string) map[string]string {
	out, raw := map[string]string{}, map[string][]byte{}
	for file, text := range files {
		raw[file] = []byte(text)
		out["rdk-fetched/"+name+"/"+file] = text
	}
	out["rdk-fetched/"+name+"/record.json"] = string(gitsource.NewRecord(gitsource.Source{URL: mailerURL, Version: "v1.0.0"}, strings.Repeat("1", 40), raw).Bytes())
	return out
}

// mailerFiles has a queue that takes a schema of another repository beside one of the project's, and what sends it both.
func mailerFiles(more ...map[string]string) map[string]string {
	files := map[string]string{
		"go.mod":             goModText,
		"schemas/sweep.yaml": jobSchema("sweep"),
		"rdk/mailer.yaml":    sourceYAML("mailer"),
		"rdk/worker.yaml":    behindAnAPI("worker"),
		"rdk/jobs.yaml":      queueWith("jobs", "worker", "schemas: [mailer/index-job, sweep]"),
		"rdk/daily.yaml":     scheduleYAML("daily", atHalfPast, "jobs: [{ schemas: [mailer/index-job], message: { id: a } }]"),
		"rdk/sender.yaml":    lambdaYAMLNamed("sender") + "connections: { jobs: [{ schemas: [mailer/index-job] }] }\n",
	}
	maps.Copy(files, fetched("mailer", map[string]string{"index-job.yaml": jobSchema("index")}))
	for _, m := range more {
		maps.Copy(files, m)
	}
	return files
}

func TestSchemasOfAnotherRepository(t *testing.T) {
	m := repoOf(t, mailerFiles())
	result, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range result.Warnings {
		if w.Code == diag.CodeFetchedUnwanted {
			t.Errorf("%+v", w)
		}
	}
	for name, wants := range map[string][]string{
		"rdk-managed/schemas/mailer/types.go":            {"package mailerschemas", "type IndexJob struct", "rdk-fetched/mailer/index-job.yaml"},
		"rdk-managed/schemas/types.go":                   {"package schemas", "type Sweep struct"},
		"handlers/worker/jobs_mailer_index_job_queue.go": {"JobsMailerIndexJob(", "queue.Message[mailerschemas.IndexJob]", `mailerschemas "`},
		"rdk-managed/queues/worker/queues.go":            {`"index": queue.To(calls.JobsMailerIndexJob)`, `"sweep": queue.To(calls.JobsSweep)`},
		"rdk-managed/lambda/sender/send/jobs/client.go":  {"mailerschemas.NewIndexJob(message)"},
	} {
		text := string(m.Files()[name])
		for _, want := range wants {
			if !strings.Contains(strings.Join(strings.Fields(text), " "), want) {
				t.Errorf("%s has no %s:\n%s", name, want, text)
			}
		}
	}
	// What the schema fixes is in the schedule's message.
	if got := moduleInputs(t, m.ReadFile, "daily")["inputs"].(map[string]any)["jobs"]; got != `{"id":"a","task":"index"}` {
		t.Error(got)
	}

	// Without the definition nothing of it stays, but the copies are said to have no use.
	gone := map[string]string{"rdk/jobs.yaml": queueWith("jobs", "worker", "schemas: [sweep]"), "rdk/daily.yaml": "", "rdk/sender.yaml": "", "rdk/mailer.yaml": ""}
	for name, text := range gone {
		if m.Files()[name] = []byte(text); text == "" {
			delete(m.Files(), name)
		}
	}
	if result, err = Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if _, still := m.Files()["rdk-managed/schemas/mailer/types.go"]; still {
		t.Error("the types are still there")
	}
	if !slices.ContainsFunc(result.Warnings, func(d diag.Diagnostic) bool { return d.Code == diag.CodeFetchedUnwanted }) {
		t.Errorf("nothing says that the copies have no use: %+v", result.Warnings)
	}
}

func TestMistakesWithSchemasOfAnotherRepository(t *testing.T) {
	jobs := func(names string) map[string]string {
		return map[string]string{"rdk/jobs.yaml": queueWith("jobs", "worker", "schemas: ["+names+"]")}
	}
	classified := map[string]string{"rdk/our-data.yaml": ourData}
	for _, name := range []string{"worker", "jobs", "sender"} {
		classified["rdk/"+name+".yaml"] = mailerFiles()["rdk/"+name+".yaml"] + "data_classification: protected\n"
	}
	of := func(class string) map[string]string {
		return fetched("mailer", map[string]string{"index-job.yaml": jobSchema("index") + "x-rdk-data-classification: " + class + "\n"})
	}
	record := "rdk-fetched/mailer/record.json"
	for name, tt := range map[string]struct {
		files                     []map[string]string
		code, file, summary, hint string // no code is no mistake
	}{
		"no copies":                   {[]map[string]string{{record: ""}}, diag.CodeFetchedMissing, "mailer.yaml", "there is no " + record, "run rdk fetch mailer"},
		"another version":             {[]map[string]string{{"rdk/mailer.yaml": strings.Replace(sourceYAML("mailer"), "v1.0.0", "v2.0.0", 1)}}, diag.CodeFetchedOtherVersion, "mailer.yaml", "v2.0.0", "run rdk fetch mailer"},
		"an edited copy":              {[]map[string]string{{"rdk-fetched/mailer/index-job.yaml": jobSchema("index") + "# mine\n"}}, diag.CodeFetchedEdited, "rdk-fetched/mailer/index-job.yaml", "was changed", "write a schema of your own in schemas/"},
		"one that rdk cannot use":     {[]map[string]string{fetched("mailer", map[string]string{"index-job.yaml": jobSchema("index") + "not: {}\n"})}, diag.CodeFetchedUnusable, "rdk-fetched/mailer/index-job.yaml", "not", "take another version of mailer"},
		"a branch as the version":     {[]map[string]string{{"rdk/mailer.yaml": strings.Replace(sourceYAML("mailer"), "v1.0.0", "main", 1)}}, diag.CodeFieldBadFormat, "mailer.yaml", "", ""},
		"an unknown schema":           {[]map[string]string{jobs("mailer/index-jbo, sweep")}, diag.CodeSchemaUnknown, "jobs.yaml", `no schema called "mailer/index-jbo"`, "mailer/index-job"},
		"an unknown source":           {[]map[string]string{jobs("letters/open, sweep")}, diag.CodeSchemaUnknown, "jobs.yaml", `no schema called "letters/open"`, `no definition "letters" of the kind external-schemas`},
		"the project's has no source": {[]map[string]string{jobs("index-job, sweep")}, diag.CodeSchemaUnknown, "jobs.yaml", `no schema called "index-job"`, ""},
		"two slashes":                 {[]map[string]string{jobs("mailer/a/b, sweep")}, diag.CodeFieldBadFormat, "jobs.yaml", "", ""},
		"not told apart":              {[]map[string]string{fetched("mailer", map[string]string{"index-job.yaml": jobSchema("sweep")})}, diag.CodeSchemaNotToldApart, "jobs.yaml", "mailer/index-job", ""},
		"does not fit":                {[]map[string]string{{"rdk/daily.yaml": scheduleYAML("daily", atHalfPast, "jobs: [{ schemas: [mailer/index-job], message: { nr: a } }]")}}, diag.CodeSchemaMismatch, "daily.yaml", `"mailer/index-job"`, ""},
		"the same name of a method":   {[]map[string]string{{"schemas/mailer-index-job.yaml": jobSchema("other")}, jobs("mailer/index-job, mailer-index-job")}, diag.CodeSchemaName, "jobs.yaml", "MailerIndexJob", "rename"},
		"two sources, one package": {[]map[string]string{{"rdk/mail-er.yaml": sourceYAML("mail-er")}, fetched("mail-er", map[string]string{"a.yaml": jobSchema("")})},
			diag.CodeSchemaName, "mailer.yaml", "mailerschemas", "rename"},
		"a source called internal":         {[]map[string]string{{"rdk/other.yaml": sourceYAML("internal")}}, diag.CodeReservedName, "other.yaml", `"internal"`, "another name"},
		"a source called vendor":           {[]map[string]string{{"rdk/other.yaml": sourceYAML("vendor")}}, diag.CodeReservedName, "other.yaml", `"vendor"`, "another name"},
		"a source called testdata":         {[]map[string]string{{"rdk/other.yaml": sourceYAML("testdata")}}, diag.CodeReservedName, "other.yaml", `"testdata"`, "another name"},
		"a name that is a class here":      {[]map[string]string{classified, of("protected")}, "", "", "", ""},
		"a name that is no class here":     {[]map[string]string{classified, of("secret")}, diag.CodePolicyEntryUnknown, "rdk-fetched/mailer/index-job.yaml", "secret", "another repository's"},
		"a name, and no classes here":      {[]map[string]string{of("secret")}, "", "", "", ""},
		"somebody connects to the source":  {[]map[string]string{{"rdk/sender.yaml": lambdaYAMLNamed("sender") + "connections: { mailer: [{}] }\n"}}, diag.CodeConnectionTargetNoOffer, "sender.yaml", "", ""},
		"a policy's reference to a source": {[]map[string]string{jobs("mailer, sweep")}, diag.CodeSchemaUnknown, "jobs.yaml", `no schema called "mailer"`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			files := mailerFiles(tt.files...)
			maps.DeleteFunc(files, func(_, text string) bool { return text == "" })
			_, err := Run(repoOf(t, files), "v")
			if tt.code == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			var d *diag.Error
			if !errors.As(err, &d) {
				t.Fatalf("got %v", err)
			}
			if d.Code != tt.code || d.File != tt.file || !strings.Contains(d.Summary, tt.summary) || !strings.Contains(d.Hint, tt.hint) || d.Hint == "" {
				t.Errorf("got %+v", d)
			}
		})
	}
}
