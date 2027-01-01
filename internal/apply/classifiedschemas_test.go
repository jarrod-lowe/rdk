package apply

import (
	"strings"
	"testing"
)

// classed is a schema that says it is of a class, with a field that says it is of another. Each can be "" for none.
func classed(whole, field string) string {
	out := "description: A job\ntype: object\n"
	if whole != "" {
		out += "x-rdk-data-classification: " + whole + "\n"
	}
	out += "properties:\n  id: { type: string }\n"
	if field != "" {
		out += "  who: { type: string, x-rdk-data-classification: " + field + " }\n"
	}
	return out
}

// Each way in which a schema, or a field in it, can be of another classification than what carries it.
func TestTheClassificationsOfASchemaOnAConnection(t *testing.T) {
	sends := func(sender, queue, schema, more string) dataCase {
		return dataCase{definitions: map[string]string{"api": as("lambda", sender, to("jobs", "schemas: [job]"+more)), "jobs": as("queue", queue)},
			files: map[string]string{"schemas/job.yaml": schema}}
	}
	want := func(c dataCase, says []string, want ...string) dataCase {
		c.want, c.says = want, says
		return c
	}
	const at = "not-allowed error api.yaml connections.jobs[0]"
	checkData(t, map[string]dataCase{
		"nothing said":             sends("internal", "internal", classed("", ""), ""),
		"the same":                 sends("internal", "internal", classed("internal", "internal"), ""),
		"one that can become it":   sends("protected", "protected", classed("internal", "public"), ""),
		"the whole":                want(sends("internal", "internal", classed("protected", ""), ""), []string{`schema "job" has protected data in it (schemas/job.yaml:3`, "cannot become internal"}, at),
		"a field":                  want(sends("internal", "internal", classed("", "protected"), ""), []string{"schemas/job.yaml:5", "properties.who"}, at),
		"both say the same":        want(sends("internal", "internal", classed("protected", "protected"), ""), nil, at),
		"two that are wrong":       want(sends("public", "public", classed("protected", "internal"), ""), nil, at, at),
		"a reason does not excuse": want(sends("protected", "internal", classed("protected", ""), ", "+states+"internal"+from+"protected"+because), []string{"says that it is internal", "A reason does not excuse it"}, at),
		"what is stated counts":    sends("internal", "protected", classed("protected", ""), ", "+states+"protected"+because),
		"without classifications":  {definitions: map[string]string{"api": as("lambda", "", to("jobs", "schemas: [job]")), "jobs": as("queue", ""), "our-data": "alarms\nlogs: { refused: { description: d, function: api, message: refused, count_over: 5, within: hour } }\n"}, files: map[string]string{"schemas/job.yaml": classed("internal", "")}, want: []string{"policy-entry-unknown error schemas/job.yaml x-rdk-data-classification"}, says: []string{"the project has no data classifications"}},
	})
}

func TestTheClassificationsInASchema(t *testing.T) {
	file := func(text string) dataCase {
		return dataCase{definitions: map[string]string{"api": as("lambda", "internal")}, files: map[string]string{"schemas/job.yaml": text, "schemas/who.yaml": classed("protected", "")}}
	}
	want := func(c dataCase, says string, want ...string) dataCase {
		c.want, c.says = want, []string{says}
		return c
	}
	const field = "not-allowed error schemas/job.yaml properties.who.x-rdk-data-classification"
	checkData(t, map[string]dataCase{
		"nobody uses it":       file(classed("protected", "internal")),
		"an unknown one":       want(file(classed("protectd", "")), `did you mean "protected"?`, "policy-entry-unknown error schemas/job.yaml x-rdk-data-classification"),
		"an unknown field":     want(file(classed("", "secret")), "secret", "policy-entry-unknown error schemas/job.yaml properties.who.x-rdk-data-classification"),
		"a field is stricter":  want(file(classed("internal", "protected")), "it is in what is internal (schemas/job.yaml:3)", field),
		"another schema is":    want(file("description: A\nx-rdk-data-classification: internal\ntype: object\nproperties: { who: { $ref: who.yaml } }\n"), "internal (schemas/job.yaml:2)", "not-allowed error schemas/who.yaml x-rdk-data-classification"),
		"another, stated less": want(file("description: A\ntype: object\nproperties: { who: { $ref: who.yaml, x-rdk-data-classification: internal } }\n"), "internal (schemas/job.yaml:3)", "not-allowed error schemas/who.yaml x-rdk-data-classification"),
		"another, stated more": want(file("description: A\ntype: object\nproperties: { who: { $ref: who.yaml, x-rdk-data-classification: health } }\n"), "protected cannot become", "not-allowed error schemas/who.yaml x-rdk-data-classification"),
	})
	lowered := file(classed("internal", "protected"))
	lowered.files["rdk/levels.yaml"] = "kind: policy/data-classification\nname: levels\ndescription: d\nfindings: { not_allowed: warning }\n"
	lowered.want = []string{"not-allowed warning schemas/job.yaml properties.who.x-rdk-data-classification"}
	checkData(t, map[string]dataCase{"with the level of the project": lowered})
}

// A schema can also be named in other places than the connection that carries the data.
func TestTheClassificationsOfASchemaElsewhere(t *testing.T) {
	protected := map[string]string{"schemas/job.yaml": classed("protected", "")}
	table := func(bus string) string {
		return as("dynamodb-table", "protected", "connections: { events: [{ event: placed, schemas: [job], reshape: { id: \"${new.id}\" }"+bus+" }] }\n")
	}
	quiet := ", " + states + "internal" + from + "protected" + because
	apis := func(api, function, call, in, out string) dataCase {
		c := apiWith(api, function, call, false)
		text := strings.Replace(apiText, "operationId: listThreads,", "operationId: listThreads, "+call+"parameters: [{ name: q, in: query, schema: { type: string, x-rdk-data-classification: "+in+" } }],", 1)
		c.files["api/openapi.yaml"] = strings.Replace(text, `{ "200": { description: d } }`, `{ "200": { description: d, content: { application/json: { schema: { type: string, x-rdk-data-classification: `+out+` } } } } }`, 1)
		return c
	}
	with := func(c dataCase, says string, want ...string) dataCase {
		c.want = want
		if len(want) > 0 {
			c.says = []string{says}
		}
		return c
	}
	const call = `paths["/threads"].get`
	checkData(t, map[string]dataCase{
		"a queue hands it on": {definitions: map[string]string{"api": "lambda\n" + states + "internal\n", "worker": "lambda\n" + states + "internal\n", "jobs": as("queue", "internal", to("worker", "schemas: [job]"))}, files: protected,
			want: []string{"not-allowed error jobs.yaml connections.worker[0]"}},
		"a schedule": {definitions: map[string]string{"daily": as("schedule", "", atHalfPast+"\n", to("jobs", "schemas: [job], message: { id: a }")), "jobs": as("queue", "internal")}, files: protected,
			want: []string{"not-allowed error daily.yaml connections.jobs[0]"}},
		"an event, where it is sent": {definitions: map[string]string{"events": as("event-bus", "internal"), "orders": table(quiet)}, files: protected,
			want: []string{"not-allowed error orders.yaml connections.events[0]"}},
		"an event, where it is heard": {definitions: map[string]string{"events": as("event-bus", "protected"), "orders": table(""), "jobs": as("queue", "internal", to("events", "events: [placed]"+quiet))}, files: protected,
			want: []string{"not-allowed error jobs.yaml connections.events[0]"}, says: []string{`which the event "placed" has`}},
		"what a function gets": {definitions: map[string]string{"worker": as("lambda", "internal", "input: { schema: job }\noutput: { type: Done }\n")}, files: protected,
			want: []string{"not-allowed error worker.yaml input"}},
		"what it answers": {definitions: map[string]string{"worker": as("lambda", "internal", "input: { type: Note }\noutput: { schema: job }\n")}, files: protected,
			want: []string{"not-allowed error worker.yaml output"}},
		"a request":         with(apis("internal", "internal", "", "protected", "public"), "the request has protected data in it (api/openapi.yaml:", "not-allowed error api/openapi.yaml "+call),
		"an answer":         with(apis("internal", "internal", "", "public", "protected"), "an answer has protected data in it", "not-allowed error api/openapi.yaml "+call),
		"an API, both fine": with(apis("protected", "protected", "", "internal", "protected"), ""),
		"an API, unknown":   with(apis("protected", "protected", "", "secret", "protected"), "secret", "policy-entry-unknown error api/openapi.yaml "+call+".parameters[0].schema.x-rdk-data-classification"),
		"an API, with a call that says it is less": with(apis("protected", "protected", "x-rdk-data-classification: public, x-rdk-classification-lowered-from: protected, x-rdk-classification-reason: Only the names of apps, ", "internal", "public"),
			"says that it is public", "not-allowed error api/openapi.yaml "+call),
	})
}

// A step says more of its schema than the connection to the function does, and a channel has no connection.
func TestTheClassificationsOfStepsAndChannels(t *testing.T) {
	classes := strings.Replace(threeClasses, "description: d\n", "description: d\nfindings: { not_classified: ignore }\n", 1)
	steps := jobFiles(map[string]string{"rdk/our-data.yaml": classes, "schemas/erase.yaml": classed("protected", ""), "schemas/answer.yaml": classed("", "protected"),
		"rdk/ask.yaml": behindAnAPI("ask-owner") + states + "internal\n", "rdk/erase.yaml": behindAnAPI("erase") + states + "internal\n", "rdk/front.yaml": lambdaYAMLNamed("front"),
		"rdk/close.yaml":       closeYAML + states + "internal\n",
		"workflows/close.yaml": strings.NewReplacer("x-rdk-input: EraseJob", "x-rdk-input-schema: erase", "x-rdk-output: Answer", "x-rdk-output-schema: answer").Replace(closeText)})
	got, ds := foundIn(t, steps)
	if text := strings.Join(got, "\n"); len(got) != 3 || strings.Count(text, "not-allowed error workflows/close.yaml States.") != 3 || !strings.Contains(text, "States.AskOwner.x-rdk-output-schema") {
		t.Errorf("%s\n%+v", text, ds)
	}
	live := liveFiles(map[string]string{"rdk/our-data.yaml": classes, "schemas/job.yaml": classed("", "protected"), "rdk/may-listen.yaml": behindAnAPI("may-listen") + states + "internal\n",
		"rdk/live.yaml": strings.Replace(liveYAML, "message: { type: Changes }", "message: { schema: job }", 1) + states + "internal\n"})
	got, ds = foundIn(t, live)
	if len(got) != 1 || got[0] != "not-allowed error live.yaml channels.changes.message" {
		t.Errorf("%q\n%+v", got, ds)
	}
}
