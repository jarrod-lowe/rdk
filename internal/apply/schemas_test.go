package apply

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// jobSchema is a schema of a job, with a task of its own unless that is empty.
func jobSchema(task string) string {
	if task == "" {
		return "description: A job\ntype: object\nrequired: [id]\nproperties:\n  id: { type: string, maxLength: 20 }\n  due: { type: string, format: date-time }\n"
	}
	return "description: A job\ntype: object\nrequired: [task, id]\nproperties:\n  task: { const: " + task + " }\n  id: { type: string, maxLength: 20 }\n  due: { type: string, format: date-time }\n"
}

// schemaFiles has a schedule, a table through a bus, and a function that send to queues whose functions name schemas.
func schemaFiles(more map[string]string) map[string]string {
	files := map[string]string{
		"go.mod":             goModText,
		"schemas/sweep.yaml": jobSchema("sweep"), "schemas/index.yaml": jobSchema("index"), "schemas/plain.yaml": jobSchema(""), "schemas/order-placed.yaml": jobSchema("order-placed"),
		"rdk/worker.yaml":  behindAnAPI("worker"),
		"rdk/jobs.yaml":    queueWith("jobs", "worker", "schemas: [index, sweep]"),
		"rdk/daily.yaml":   scheduleYAML("daily", atHalfPast, `jobs: [{ schemas: [sweep], message: { id: a, due: "${due_at}" } }]`),
		"rdk/sender.yaml":  lambdaYAMLNamed("sender") + "connections: { jobs: [{ schemas: [index] }] }\n",
		"rdk/events.yaml":  "kind: event-bus\nname: events\ndescription: d\n",
		"rdk/table.yaml":   tableSending("schemas: [order-placed], reshape: { id: \"${new.id}\" }"),
		"rdk/orders.yaml":  queueWith("orders", "worker", "schemas: [order-placed]") + "  events: [{ events: [placed] }]\n",
		"rdk/untyped.yaml": queueYAML("untyped", "worker", "Job"),
	}
	maps.Copy(files, more)
	return files
}

func tableSending(settings string) string {
	return "kind: dynamodb-table\nname: table\ndescription: d\nconnections: { events: [{ event: placed, " + settings + " }] }\n"
}

func TestSchemas(t *testing.T) {
	m := repoOf(t, schemaFiles(nil))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	// The schedule's message has what the schema requires, and so has the event.
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "daily")["inputs"]); got != `map[jobs:{"due":"<aws.scheduler.scheduled-time>","id":"a","task":"sweep"}]` {
		t.Error(got)
	}
	for name, wants := range map[string][]string{
		"rdk-managed/table-relay/tables/table.json": {`order-placed`},
		"rdk-managed/schemas/types.go":              {"type Sweep struct", "func NewSweep(v Sweep) (Sweep, error)"},
		"handlers/worker/jobs_sweep_queue.go":       {"m queue.Message[schemas.Sweep]) error", "of the schema sweep"},
		"handlers/worker/jobs_index_queue.go":       {"func (h *Handler) JobsIndex("},
		"handlers/worker/orders_queue.go":           {"func (h *Handler) Orders(ctx context.Context, m queue.Message[schemas.OrderPlaced]) error"},
		"rdk-managed/queues/worker/queues.go":       {`queue.Several("task", map[string]queue.Route{`, `"sweep": queue.To(calls.JobsSweep)`, `"untyped": queue.To(calls.Untyped)`, "userhandler.Job"},
		"rdk-managed/queue/several.go":              {"func Several("},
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
	if _, err := m.ReadFile("handlers/worker/sweep_type.go"); err == nil {
		t.Error("there is a file for a type that is rdk's")
	}
}

// A side that names no schema leaves nothing to compare.
func TestSchemasOnOneSide(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"the queue has a type":            {"rdk/jobs.yaml": queueYAML("jobs", "worker", "Job")},
		"the senders say nothing":         {"rdk/daily.yaml": scheduleYAML("daily", atHalfPast, `jobs: [{ message: { no: matter } }]`), "rdk/sender.yaml": lambdaYAMLNamed("sender") + "connections: { jobs: [{}] }\n"},
		"the queue has no function":       {"rdk/jobs.yaml": "kind: queue\nname: jobs\ndescription: d\n"},
		"the event goes to a type":        {"rdk/orders.yaml": queueWith("orders", "worker", "message: { type: Order }") + "  events: [{ events: [placed] }]\n"},
		"the event says nothing":          {"rdk/table.yaml": tableSending(`reshape: { no: "${new.matter}" }`)},
		"nobody uses a schema":            {"schemas/more.yaml": jobSchema("more")},
		"the schedule says what is fixed": {"rdk/daily.yaml": scheduleYAML("daily", atHalfPast, `jobs: [{ schemas: [sweep], message: { id: a, task: sweep } }]`)},
	} {
		if _, err := Run(repoOf(t, schemaFiles(files)), "v"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A schema can have fixed values only, and then there is nothing to write.
func TestAMessageOfFixedValuesOnly(t *testing.T) {
	fixed := func(task string) string {
		return "description: A job\ntype: object\nrequired: [task]\nproperties:\n  task: { const: " + task + " }\n"
	}
	m := repoOf(t, schemaFiles(map[string]string{
		"schemas/sweep.yaml":        fixed("sweep"),
		"schemas/order-placed.yaml": fixed("order-placed"),
		"rdk/daily.yaml":            scheduleYAML("daily", atHalfPast, "jobs: [{ schemas: [sweep], message: {} }]"),
		"rdk/table.yaml":            tableSending("schemas: [order-placed], reshape: {}"),
	}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "daily")["inputs"]); got != `map[jobs:{"task":"sweep"}]` {
		t.Error(got)
	}
	if b, err := m.ReadFile("rdk-managed/table-relay/tables/table.json"); err != nil || !strings.Contains(string(b), "order-placed") {
		t.Errorf("%v: %s", err, b)
	}
}

func TestMistakesWithSchemas(t *testing.T) {
	daily := func(settings string) map[string]string {
		return map[string]string{"rdk/daily.yaml": scheduleYAML("daily", atHalfPast, "jobs: [{ "+settings+" }]")}
	}
	table := func(settings string) map[string]string {
		return map[string]string{"rdk/table.yaml": tableSending(settings)}
	}
	for name, tt := range map[string]struct {
		files                            map[string]string
		code, file, field, summary, hint string
	}{
		"a schedule's unknown schema": {daily("schemas: [swep], message: { id: a }"), diag.CodeSchemaUnknown, "daily.yaml", "connections.jobs[0].schemas[0]", `no schema called "swep"`, `"sweep"`},
		"two for a schedule":          {daily("schemas: [sweep, index], message: { id: a }"), "", "daily.yaml", "connections.jobs[0].schemas", "", ""},
		"none in the list":            {daily("schemas: [], message: { id: a }"), "", "daily.yaml", "connections.jobs[0].schemas", "", ""},
		"one without a list":          {daily("schemas: sweep, message: { id: a }"), "", "daily.yaml", "connections.jobs[0].schemas", "", ""},
		"a field is missing":          {daily("schemas: [sweep], message: { due: \"${due_at}\" }"), diag.CodeSchemaMismatch, "daily.yaml", "connections.jobs[0].message.id", `the schedule "daily" sends what does not fit the schema "sweep" (schemas/sweep.yaml)`, "add"},
		"empty, with nothing fixed":   {daily("schemas: [plain], message: {}"), diag.CodeFieldNotObject, "daily.yaml", "connections.jobs[0].message", "something in it", ""},
		"a field too many":            {daily("schemas: [sweep], message: { id: a, tasks: b }"), diag.CodeSchemaMismatch, "daily.yaml", "connections.jobs[0].message.tasks", "no such field", `"task"`},
		"another fixed value":         {daily("schemas: [sweep], message: { id: a, task: index }"), diag.CodeSchemaMismatch, "daily.yaml", "connections.jobs[0].message.task", "sweep", ""},
		"no time":                     {daily("schemas: [sweep], message: { id: a, due: \"at ${due_at}\" }"), diag.CodeSchemaMismatch, "daily.yaml", "connections.jobs[0].message.due", "date-time", ""},
		"too long":                    {daily("schemas: [sweep], message: { id: a23456789012345678901 }"), diag.CodeSchemaMismatch, "daily.yaml", "connections.jobs[0].message.id", "20", ""},
		"not one of the queue's":      {daily("schemas: [plain], message: { id: a }"), diag.CodeSchemaNotTaken, "daily.yaml", "connections.jobs[0].schemas[0]", `sends to the queue "jobs" with the schema "plain", and the queue's function takes index, sweep (connections.worker[0].schemas in jobs.yaml)`, "add plain"},
		"a function's is not":         {map[string]string{"rdk/sender.yaml": lambdaYAMLNamed("sender") + "connections: { jobs: [{ schemas: [index, plain] }] }\n"}, diag.CodeSchemaNotTaken, "sender.yaml", "connections.jobs[0].schemas[1]", "plain", "add plain"},
		"an event's is not":           {table("schemas: [plain], reshape: { id: a }"), diag.CodeSchemaNotTaken, "table.yaml", "connections.events[0].schemas[0]", `sends the event "placed", which goes to the queue "orders"`, "add plain"},
		"an event lacks a field":      {table("schemas: [order-placed], reshape: { due: \"${new.due}\" }"), diag.CodeSchemaMismatch, "table.yaml", "connections.events[0].reshape.id", "requires", ""},
		"an event has one too many":   {table("schemas: [order-placed], reshape: { id: a, more: \"${new.due}\" }"), diag.CodeSchemaMismatch, "table.yaml", "connections.events[0].reshape.more", "no such field", ""},
		"an event's other value":      {table("schemas: [order-placed], reshape: { id: a, task: other }"), diag.CodeSchemaMismatch, "table.yaml", "connections.events[0].reshape.task", "order-placed", ""},
		"a fixed value from the row":  {table("schemas: [order-placed], reshape: { id: a, task: \"${new.task}\" }"), diag.CodeSchemaMismatch, "table.yaml", "connections.events[0].reshape.task", "order-placed", "leave it out"},
		"an event's unknown schema":   {table("schemas: [placed], reshape: { id: a }"), diag.CodeSchemaUnknown, "table.yaml", "connections.events[0].schemas[0]", "placed", "schemas/placed.yaml"},
		"nothing tells them apart":    {map[string]string{"rdk/jobs.yaml": queueWith("jobs", "worker", "schemas: [index, sweep, plain]")}, diag.CodeSchemaNotToldApart, "jobs.yaml", "connections.worker[0].schemas", "index, sweep, plain", "const"},
		"a type and a schema":         {map[string]string{"rdk/jobs.yaml": queueWith("jobs", "worker", "message: { type: Job }", "schemas: [index, sweep]")}, diag.CodeSchemaAndType, "jobs.yaml", "connections.worker[0].schemas", "both", "keep"},
		"a schema as the message":     {map[string]string{"rdk/jobs.yaml": queueWith("jobs", "worker", "message: { schema: index }")}, diag.CodeBadTypeRef, "jobs.yaml", "connections.worker[0].message", "schemas", ""},
		"the same method": {map[string]string{"rdk/more.yaml": queueWith("jobs-index", "worker", "schemas: [index]")},
			diag.CodeQueueMethodClash, "", "name", "JobsIndex", "rename"},
		"a schema that can be null":    {map[string]string{"schemas/index.yaml": "description: A job\ntype: [object, 'null']\nproperties: { id: { type: string } }\n"}, diag.CodeSchemaCanBeNull, "jobs.yaml", "connections.worker[0].schemas[0]", "index", "anyOf"},
		"a function's input":           {map[string]string{"rdk/note.yaml": behindAnAPI("note") + "input: { schema: note }\noutput: { aws: S3Event }\n"}, diag.CodeSchemaUnknown, "note.yaml", "input", "note", ""},
		"the input of a queue's":       {map[string]string{"rdk/worker.yaml": behindAnAPI("worker") + "input: { schema: index }\n"}, diag.CodeQueueFunctionTypes, "worker.yaml", "input", "", "remove input"},
		"a broken schema":              {map[string]string{"schemas/index.yaml": "type: string\n"}, diag.CodeSchemaInvalid, "schemas/index.yaml", "", "description", ""},
		"a schema for a step function": {map[string]string{"rdk/close.yaml": "kind: stepfunction\nname: close\ndescription: d\nsteps: workflows/close.yaml\nconnections: { jobs: [{ schemas: [index] }] }\n", "workflows/close.yaml": "StartAt: A\nStates:\n  A: { Type: Task, x-rdk-connection: jobs, Resource: \"arn:aws:states:::sqs:sendMessage\", Arguments: { MessageBody: a }, End: true }\n"}, diag.CodeUnknownField, "close.yaml", "connections.jobs[0].schemas", "", "profile"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, schemaFiles(tt.files)), "v")
			var d *diag.Error
			if !errors.As(err, &d) {
				t.Fatalf("got %v", err)
			}
			if tt.code != "" && d.Code != tt.code || tt.file != "" && d.File != tt.file || d.Field != tt.field || !strings.Contains(d.Summary, tt.summary) || !strings.Contains(d.Hint, tt.hint) || d.Hint == "" {
				t.Errorf("got %+v", d)
			}
		})
	}
}

// Everything that is wrong is in one report, with the line of a steps file.
func TestStepsAndChannelsNameSchemas(t *testing.T) {
	files := jobFiles(map[string]string{"workflows/close.yaml": strings.NewReplacer("x-rdk-input: EraseJob", "x-rdk-input-schema: erase", "x-rdk-output: Answer", "x-rdk-output-schema: answer").Replace(closeText)})
	_, err := Run(repoOf(t, files), "v")
	if text := fmt.Sprint(err); !strings.Contains(text, "workflows/close.yaml:8") || !strings.Contains(text, `no schema called "answer"`) || !strings.Contains(text, `no schema called "erase"`) {
		t.Errorf("%v", err)
	}
	files["schemas/erase.yaml"], files["schemas/answer.yaml"] = jobSchema("erase"), jobSchema("answer")
	m := repoOf(t, files)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
}
