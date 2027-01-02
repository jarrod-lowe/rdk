package apply

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const threeClasses = `kind: policy/data-classification
name: our-data
description: d
classifications:
  public: { description: Anyone may see it, regions: anywhere, may_be_public: true, can_become: [internal] }
  internal: { description: IDs and counts, regions: anywhere, can_become: [protected] }
  protected: { description: Mail, regions: anywhere }
  health: { description: Illnesses, regions: anywhere }
`

// dataFiles is a project with classifications, and definitions by their names. Each is its text without the name and
// the description. Nothing starts the function api.
func dataFiles(definitions map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/our-data.yaml": threeClasses}
	for name, text := range definitions {
		kindLine, rest, _ := strings.Cut(text, "\n")
		if name == "api" {
			rest += started
		}
		files["rdk/"+name+".yaml"] = "kind: " + kindLine + "\nname: " + name + "\ndescription: d\n" + rest
	}
	return files
}

const started = "input: { aws: S3Event }\noutput: { type: Done }\n"

func as(kind, class string, more ...string) string {
	if class != "" {
		class = "data_classification: " + class + "\n"
	}
	return kind + "\n" + class + strings.Join(more, "")
}

func to(target string, entries ...string) string {
	return "connections: { " + target + ": [ { " + strings.Join(entries, " }, { ") + " } ] }\n"
}

const (
	states  = "data_classification: "
	from    = ", classification_lowered_from: "
	because = ", classification_reason: Only the IDs of what changed"
)

// foundIn applies files, and is what rdk says that begins with one of the codes of a classification: each as its
// code, its level, its file and its field.
func foundIn(t *testing.T, files map[string]string) ([]string, []diag.Diagnostic) {
	t.Helper()
	res, err := Run(repoOf(t, files), "v")
	var ds []diag.Diagnostic
	var walk func(error)
	walk = func(e error) {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, x := range j.Unwrap() {
				walk(x)
			}
			return
		}
		var d *diag.Error
		if !errors.As(e, &d) {
			t.Fatalf("not a diagnostic: %v", e)
		}
		ds = append(ds, d.Diagnostic)
	}
	if err != nil {
		walk(err)
	}
	var out []string
	var found []diag.Diagnostic
	for _, d := range append(ds, res.Warnings...) {
		level := "error"
		if d.IsWarning() {
			level = "warning"
			if !diag.HasLevel(d.Code) {
				continue // it is about something else
			}
		}
		out = append(out, strings.Join([]string{d.Code, level, d.File, d.Field}, " "))
		found = append(found, d)
	}
	return out, found
}

type dataCase struct {
	definitions map[string]string
	files       map[string]string // more, by their paths
	want        []string
	says        []string // in the first one
}

func checkData(t *testing.T, cases map[string]dataCase) {
	t.Helper()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			files := dataFiles(tc.definitions)
			maps.Copy(files, tc.files)
			got, ds := foundIn(t, files)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got  %q\nwant %q\n%+v", got, tc.want, ds)
			}
			for _, says := range tc.says {
				if text := ds[0].Summary + "\n" + ds[0].Hint; !strings.Contains(text, says) {
					t.Errorf("%s\ndoes not say %q", text, says)
				}
			}
		})
	}
}

// Each row of the design's table, for each way that data can go.
func TestTheEndsOfAConnection(t *testing.T) {
	const at = " api.yaml connections."
	pair := func(api, target, class, entry string) map[string]string {
		return map[string]string{"api": as("lambda", api, to("store", entry)), "store": as(target, class)}
	}
	read, write, both := "profile: read-only", "profile: write-only", "profile: read-write"
	named := map[string]string{"rdk/config.yaml": "kind: config\nname: api\n"}
	refused, kept := []string{"not-allowed error" + at + "store[0]"}, []string{"upgraded warning" + at + "store[0]"}
	checkData(t, map[string]dataCase{
		"the same, read":          {pair("protected", "s3-bucket", "protected", read), nil, nil, nil},
		"the same, both":          {pair("protected", "dynamodb-table", "protected", both), nil, nil, nil},
		"read what can become it": {pair("protected", "s3-bucket", "public", read), nil, nil, nil},
		"read what cannot": {pair("internal", "s3-bucket", "protected", read), nil, refused,
			[]string{`from "store" (store.yaml, protected) to "api" (api.yaml, internal), and protected cannot become internal`, "data_classification: internal\nclassification_lowered_from: protected\nclassification_reason: <"}},
		"write up into a bucket": {pair("public", "s3-bucket", "protected", write), nil, kept,
			[]string{`takes public data from "api" (api.yaml, public) to "store" (store.yaml, protected)`, "data_classification: protected"}},
		"write up into a table":   {pair("internal", "dynamodb-table", "protected", both), nil, refused, nil},
		"write up into vectors":   {pair("internal", "vector-bucket", "protected", "profile: fill"), nil, kept, nil},
		"write down":              {pair("protected", "s3-bucket", "internal", write), nil, refused, []string{`from "api" (api.yaml, protected) to "store" (store.yaml, internal)`}},
		"both, down":              {pair("protected", "s3-bucket", "internal", both), nil, refused, nil},
		"apart":                   {pair("health", "s3-bucket", "protected", both), nil, append(slices.Clone(refused), refused...), nil},
		"send up, and not kept":   {pair("internal", "queue", "protected", ""), nil, nil, nil},
		"send down":               {pair("protected", "queue", "internal", ""), nil, refused, nil},
		"a secret above":          {pair("internal", "secret", "protected", ""), nil, refused, nil},
		"a secret below":          {pair("protected", "secret", "internal", ""), nil, nil, nil},
		"stated, a read":          {pair("internal", "s3-bucket", "protected", read+", "+states+"internal"+from+"protected"+because), nil, nil, nil},
		"stated, a folder":        {pair("internal", "s3-bucket", "protected", read+", folder: names, "+states+"internal"+from+"protected"+because), nil, nil, nil},
		"stated, a write":         {pair("protected", "s3-bucket", "internal", write+", "+states+"internal"+from+"[protected]"+because), nil, nil, nil},
		"stated, and still kept":  {pair("protected", "s3-bucket", "internal", write+", "+states+"public"+from+"protected"+because), nil, kept, nil},
		"stated, that it belongs": {pair("internal", "s3-bucket", "protected", write+", "+states+"protected"), nil, nil, nil},
		"stated, and too high": {pair("protected", "queue", "public", states+"internal"+from+"protected"+because), nil, refused,
			[]string{"says that it is internal, which cannot become public"}},
		"both ends lowered":       {pair("protected", "s3-bucket", "health", both+", "+states+"public"+from+"[protected, health]"+because), nil, refused, nil},
		"named after the project": {pair("protected", "s3-bucket", "internal", write+", "+states+"internal"+from+"protected"+because), named, nil, nil},
		"named so, and an error":  {pair("protected", "s3-bucket", "internal", write), named, refused, nil},
		"one entry of several": {map[string]string{"store": as("s3-bucket", "protected"),
			"api": as("lambda", "internal", to("store", read+", folder: names, "+states+"internal"+from+"protected"+because, read+", folder: mail"))},
			nil, []string{"not-allowed error" + at + "store[1]"}, nil},
		"an address and no data": {map[string]string{"api": as("lambda", "public", to("people", "apps: [web]")), "people": strings.Replace(poolYAML, "kind: user-pool\nname: people\ndescription: Everyone\n", "user-pool\ndata_classification: protected\n", 1)},
			nil, nil, nil},
	})
}

func TestMistakesInWhatAConnectionSays(t *testing.T) {
	const field = " api.yaml connections.store[0].data_classification"
	pair := func(api, class, entry string) map[string]string {
		return map[string]string{"api": as("lambda", api, to("store", "profile: read-write, "+entry)), "store": as("s3-bucket", class)}
	}
	checkData(t, map[string]dataCase{
		"what it is lowered from is missing": {pair("internal", "protected", states+"internal"+because), nil, []string{"statement-lowered-from error" + field},
			[]string{`"store" (store.yaml, protected)`, "classification_lowered_from: protected"}},
		"the sender is another one since": {pair("internal", "protected", states+"internal"+from+"health"+because), nil, []string{"statement-lowered-from error" + field},
			[]string{"is lowered from health, and the data now comes from", "look again"}},
		"one of the two is missing": {map[string]string{"api": as("lambda", "protected", to("store", states+"public"+from+"protected"+because)), "store": as("ai-model", "health", "model: au.anthropic.claude-haiku-4-5-20251001-v1:0\n")},
			nil, []string{"statement-lowered-from error" + field}, []string{"classification_lowered_from: [health, protected]"}},
		"nothing is lowered": {map[string]string{"api": as("lambda", "internal", to("store", "profile: write-only, "+states+"protected"+from+"internal")), "store": as("s3-bucket", "protected")},
			nil, []string{"statement-lowered-from error" + field}, []string{"lowers nothing"}},
		"no reason":               {pair("internal", "protected", states+"internal"+from+"protected"), nil, []string{"statement-no-reason error" + field}, []string{"classification_reason"}},
		"not needed":              {pair("protected", "protected", states+"protected"), nil, []string{"statement-unused error" + field}, []string{"what goes there is protected anyway"}},
		"an unknown name":         {pair("protected", "protected", states+"protectd"), nil, []string{"policy-entry-unknown error" + field}, []string{`did you mean "protected"?`}},
		"on what carries no data": {map[string]string{"nightly": "schedule\ntime: \"03:30\"\ntime_zone: Pacific/Auckland\n" + to("store", states+"internal"), "store": as("lambda", "internal")}, nil, []string{"statement-unused error nightly.yaml connections.store[0].data_classification"}, []string{"no data goes along"}},
	})
}

func TestAnEndWithoutAClassification(t *testing.T) {
	const at = " api.yaml connections.store[0]"
	levels := func(level string) map[string]string {
		return map[string]string{"rdk/levels.yaml": "kind: policy/data-classification\nname: levels\ndescription: d\nexceptions: [ { resource: store, finding: not_classified, level: " + level + ", reason: Only made-up data is here } ]\n"}
	}
	pair := func(entry string) map[string]string {
		return map[string]string{"api": as("lambda", "protected", to("store", "profile: read-write"+entry)), "store": as("s3-bucket", "")}
	}
	checkData(t, map[string]dataCase{
		"an error is enough": {pair(""), nil, []string{"not-classified error store.yaml data_classification"}, nil},
		"a warning": {pair(""), levels("warning"), []string{"not-allowed error" + at},
			[]string{`"store" has no classification`, "give store a data_classification", "data_classification: protected"}},
		"nothing at all":        {pair(""), levels("ignore"), []string{"not-allowed error" + at}, nil},
		"stated":                {pair(", " + states + "protected" + because), levels("ignore"), nil, nil},
		"stated, with no why":   {pair(", " + states + "protected"), levels("ignore"), []string{"statement-no-reason error" + at + ".data_classification"}, []string{"one end has no classification"}},
		"stated, but too low":   {pair(", " + states + "internal" + because), levels("ignore"), []string{"statement-lowered-from error" + at + ".data_classification"}, nil},
		"stated, and too high":  {pair(", " + states + "health" + from + "protected" + because), levels("ignore"), []string{"not-allowed error" + at}, nil},
		"the project has none":  {map[string]string{"api": as("lambda", "", to("store", "profile: read-write")), "store": as("s3-bucket", ""), "our-data": "policy/data-classification\nfindings: { not_classified: error }\n"}, nil, []string{"finding-level-unused error our-data.yaml findings.not_classified"}, nil},
		"none, and a statement": {map[string]string{"api": as("lambda", "", to("store", "profile: read-write, "+states+"internal")), "store": as("s3-bucket", ""), "our-data": "alarms\nlogs: { refused: { description: d, function: api, message: refused, count_over: 5, within: hour } }\n"}, nil, []string{"policy-entry-unknown error" + at + ".data_classification"}, []string{"the project has no data classifications"}},
	})
}

// The narrowest scope at either end decides, and of two that are as narrow, the strictest.
func TestTheLevelBetweenTwoEnds(t *testing.T) {
	for name, tc := range map[string]struct{ levels, want string }{
		"by itself":           {"", "error"},
		"for the project":     {"findings: { not_allowed: warning }\n", "warning"},
		"ignored":             {"findings: { not_allowed: ignore }\n", ""},
		"for the sender":      {"findings_by_kind: { s3-bucket: { not_allowed: warning } }\n", "warning"},
		"for the receiver":    {"findings: { not_allowed: warning }\nfindings_by_kind: { lambda: { not_allowed: error } }\n", "error"},
		"for both":            {"findings_by_kind: { lambda: { not_allowed: ignore }, s3-bucket: { not_allowed: warning } }\n", "warning"},
		"for both, turned":    {"findings_by_kind: { lambda: { not_allowed: warning }, s3-bucket: { not_allowed: ignore } }\n", "warning"},
		"for something else":  {"findings_by_kind: { queue: { not_allowed: ignore } }\n", "error"},
		"for another finding": {"findings: { upgraded: ignore }\n", "error"},
	} {
		t.Run(name, func(t *testing.T) {
			files := dataFiles(map[string]string{"api": as("lambda", "internal", to("store", "profile: read-only")), "store": as("s3-bucket", "protected")})
			files["rdk/our-data.yaml"] += tc.levels
			var want []string
			if tc.want != "" {
				want = []string{"not-allowed " + tc.want + " api.yaml connections.store[0]"}
			}
			if got, _ := foundIn(t, files); !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

// apiWith is an API of a class whose function mail has another, with fields for listThreads and an open call if asked.
func apiWith(api, function, call string, open bool) dataCase {
	text := strings.Replace(apiText, "operationId: listThreads,", "operationId: listThreads, "+call, 1)
	if open {
		text = strings.Replace(text, "x-rdk-auth: iam }", "x-rdk-auth: iam }, anyone: { type: http, scheme: none, x-rdk-auth: open, description: Asked before a login }", 1)
		text = strings.Replace(text, "security: [{ aws: [] }]", "security: [{ anyone: [] }]", 1)
		// What is at the top may not be open, so each call says it.
		text = strings.Replace(text, "security: [{ anyone: [] }]\n", "", 1)
		text = strings.ReplaceAll(text, "responses:", "security: [{ anyone: [] }], responses:")
	}
	return dataCase{definitions: map[string]string{"core": as("http-api", api, "openapi: api/openapi.yaml\n"), "mail": as("lambda", function)},
		files: map[string]string{"api/openapi.yaml": text}}
}

const callStates, callFrom, callBecause = "x-rdk-data-classification: ", ", x-rdk-classification-lowered-from: ", ", x-rdk-classification-reason: Only the names of apps, "

func TestTheCallsOfAnAPI(t *testing.T) {
	const list, add = "api/openapi.yaml paths[\"/threads\"].get", "api/openapi.yaml paths[\"/threads\"].post"
	with := func(c dataCase, want []string, says ...string) dataCase { c.want, c.says = want, says; return c }
	checkData(t, map[string]dataCase{
		"the same": with(apiWith("protected", "protected", "", false), nil),
		"the answer is too high": with(apiWith("internal", "protected", "", false), []string{"not-allowed error " + list},
			"the call listThreads (and 1 more to the same function)", `from "mail" (mail.yaml, protected) to "core" (core.yaml, internal)`, "x-rdk-data-classification: internal\nx-rdk-classification-lowered-from: protected\n"),
		"the request is too high": with(apiWith("protected", "internal", "", false), []string{"not-allowed error " + list}),
		"one call states it":      with(apiWith("protected", "internal", callStates+"internal"+callFrom+"protected"+callBecause, false), []string{"not-allowed error " + add}, "the call addThread takes"),
		"no reason":               with(apiWith("protected", "protected", callStates+"internal"+callFrom+"protected, ", false), []string{"statement-no-reason error " + list + ".x-rdk-data-classification"}, "x-rdk-classification-reason"),
		"open":                    with(apiWith("public", "public", "", true), nil),
		"open, and not public":    with(apiWith("internal", "internal", "", true), []string{"open-to-everyone error " + list}, `the data of "core" (core.yaml, internal), which may not be public`, "x-rdk-data-classification: public"),
		"open, and the function":  with(apiWith("public", "internal", "", true), []string{"not-allowed error " + list, "open-to-everyone error " + list}),
		"open, one call says so":  with(apiWith("internal", "internal", callStates+"public"+callFrom+"internal"+callBecause, true), []string{"open-to-everyone error " + add}),
		"open, but no better":     with(apiWith("protected", "protected", callStates+"internal"+callFrom+"protected"+callBecause, true), []string{"open-to-everyone error " + list, "open-to-everyone error " + add}, "internal data, which has no may_be_public: true in our-data.yaml"),
	})
}

func TestTheResultOfAFunction(t *testing.T) {
	result := func(function, class, more string, api string) dataCase {
		c := apiWith(api, function, "", false)
		c.definitions["mail"] = as("lambda", function, to("$output", states+class+more))
		return c
	}
	with := func(c dataCase, want []string, says ...string) dataCase { c.want, c.says = want, says; return c }
	const at = " mail.yaml connections.$output[0].data_classification"
	alone := func(name, function string, more map[string]string) dataCase {
		if _, scheduled := more["nightly"]; !scheduled {
			function += started
		}
		all := map[string]string{name: function}
		maps.Copy(all, more)
		return dataCase{definitions: all}
	}
	service := func(service string) map[string]string {
		return map[string]string{"triggers": as("terraform", "public", "outputs: { rule_arn: { description: d } }\n", to("mail", "profile: invoke, service: "+service+", source: rule_arn"))}
	}
	lowered := as("lambda", "protected", to("$output", states+"public"+from+"protected"+because))
	checkData(t, map[string]dataCase{
		"lowered, for an API":         with(result("protected", "internal", from+"protected"+because, "internal"), nil),
		"not low enough":              with(result("protected", "internal", from+"protected"+because, "public"), []string{"not-allowed error api/openapi.yaml paths[\"/threads\"].get"}, "its result is internal"),
		"raised":                      with(result("internal", "protected", "", "internal"), []string{"not-allowed error api/openapi.yaml paths[\"/threads\"].get"}),
		"no longer that":              with(result("health", "internal", from+"protected"+because, "protected"), []string{"not-allowed error api/openapi.yaml paths[\"/threads\"].get", "statement-lowered-from error" + at}),
		"no reason":                   with(result("protected", "internal", from+"protected", "internal"), []string{"statement-no-reason error" + at}),
		"not needed":                  with(result("protected", "protected", "", "protected"), []string{"statement-unused error" + at}, "is protected anyway"),
		"an unknown name":             with(result("protected", "privat", "", "protected"), []string{"policy-entry-unknown error" + at}),
		"nobody calls it":             with(alone("mail", lowered, nil), []string{"statement-unused error" + at}, "goes nowhere"),
		"only a schedule does":        with(alone("mail", lowered, map[string]string{"nightly": "schedule\ntime: \"03:30\"\ntime_zone: Pacific/Auckland\n" + to("mail", "")}), []string{"statement-unused error" + at}, "goes nowhere"),
		"a service that takes it":     with(alone("mail", lowered, service("cognito-idp.amazonaws.com")), nil),
		"a service that does not":     with(alone("mail", lowered, service("events.amazonaws.com")), []string{"statement-unused error" + at}),
		"a service, and nothing said": with(alone("mail", as("lambda", "protected"), service("cognito-idp.amazonaws.com")), []string{"not-allowed error triggers.yaml connections.mail[0]"}, `from "mail" (mail.yaml, protected) to "triggers"`),
	})
}

// What a definition says of its log and its traces has the same rules as what it says of its result.
func TestTheLogAndTheTracesOfAFunction(t *testing.T) {
	const noTraces = "rdk/no-traces.yaml"
	never := map[string]string{noTraces: "kind: policy/traces\nname: no-traces\ndescription: d\ntraces: { never: { record: { default: false } } }\n"}
	function := func(class, name, entry string) map[string]string {
		return map[string]string{"api": as("lambda", class, to(name, entry))}
	}
	lowered := states + "internal" + from + "protected"
	for _, name := range []string{"$logs", "$traces"} {
		at := " api.yaml connections." + name + "[0].data_classification"
		checkData(t, map[string]dataCase{
			name + " lowered":              {definitions: function("protected", name, lowered+because)},
			name + " raised":               {definitions: function("internal", name, states+"protected")},
			name + " with no reason":       {function("protected", name, lowered), nil, []string{"statement-no-reason error" + at}, []string{"classification_reason"}},
			name + " with no word of it":   {function("protected", name, states+"internal"), nil, []string{"statement-lowered-from error" + at}, []string{"classification_lowered_from: protected"}},
			name + " no longer that":       {function("health", name, lowered+because), nil, []string{"statement-lowered-from error" + at}, nil},
			name + " not needed":           {function("protected", name, states+"protected"), nil, []string{"statement-unused error" + at}, []string{"protected anyway"}},
			name + " of an unknown name":   {function("protected", name, states+"privat"), nil, []string{"policy-entry-unknown error" + at}, nil},
			name + " of another, upgraded": {definitions: function("public", name, states+"internal")},
		})
	}
	checkData(t, map[string]dataCase{
		// Where they are recorded can differ by environment, so what is said of them may be there in any case.
		"of traces that nothing records": {definitions: function("protected", "$traces", "trace_policy: never, "+lowered+because), files: never},
	})
}

func TestWhatEveryoneGets(t *testing.T) {
	site := func(site, files, entry string) map[string]string {
		return map[string]string{"site": as("cdn", site, to("web", entry)), "web": as("s3-bucket", files, "served_by: site\n")}
	}
	const at = " site.yaml "
	checkData(t, map[string]dataCase{
		"public": {site("public", "public", ""), nil, nil, nil},
		"a bucket that is not": {site("public", "protected", ""), nil, []string{"not-allowed error" + at + "connections.web[0]"},
			[]string{`from "web" (web.yaml, protected) to "site" (site.yaml, public)`}},
		"a CDN that may not": {site("internal", "internal", ""), nil, []string{"open-to-everyone error" + at + "data_classification"},
			[]string{"gives everyone what it serves, and internal has no may_be_public: true in our-data.yaml"}},
		"stated": {site("public", "internal", states+"public"+from+"internal"+because), nil, nil, nil},
	})
	files := dataFiles(site("", "public", ""))
	files["rdk/our-data.yaml"] += "findings: { not_classified: ignore }\n"
	if got, _ := foundIn(t, files); !slices.Equal(got, []string{"open-to-everyone error site.yaml data_classification", "not-allowed error site.yaml connections.web[0]"}) {
		t.Errorf("%q", got)
	}
}

// Both directions count for a module of the user's own, as nobody says which way data goes.
func TestCustomTerraform(t *testing.T) {
	const access = "outputs: { arn: { description: d } }\naccess: { take: { description: Take jobs, statements: [ { Effect: Allow, Action: sqs:ReceiveMessage, Resource: \"${outputs.arn}\" } ] } }\n"
	project := func(api, module, entry string) map[string]string {
		return map[string]string{"api": as("lambda", api, to("jobs", "profile: take"+entry)), "jobs": as("terraform", module, access)}
	}
	const at = "error api.yaml connections.jobs[0]"
	checkData(t, map[string]dataCase{
		"by itself":               {map[string]string{"shelf": as("terraform", "internal")}, nil, nil, nil},
		"the same":                {project("internal", "internal", ""), nil, nil, nil},
		"the module is above":     {project("internal", "protected", ""), nil, []string{"not-allowed " + at}, []string{`from "jobs" (jobs.yaml, protected) to "api"`}},
		"the module is below":     {project("protected", "internal", ""), nil, []string{"not-allowed " + at}, []string{`from "api" (api.yaml, protected) to "jobs"`}},
		"stated":                  {project("protected", "internal", ", "+states+"internal"+from+"protected"+because), nil, nil, nil},
		"it reads a bucket":       {map[string]string{"shelf": as("terraform", "internal", to("store", "profile: read-only")), "store": as("s3-bucket", "protected")}, nil, []string{"not-allowed error shelf.yaml connections.store[0]"}, nil},
		"it gets an address only": {map[string]string{"shelf": as("terraform", "internal", "inputs: { bucket: { ref: store.name } }\n"), "store": as("s3-bucket", "protected")}, nil, nil, nil},
	})
}

func TestEventsQueuesAndLiveUpdates(t *testing.T) {
	events := func(table, bus, queue, worker, sent, got string) map[string]string {
		return map[string]string{
			"threads": as("dynamodb-table", table, "connections: { events: [ { event: thread-changed, on: [changed], reshape: { thread: \"${new.PK}\" }"+sent+" } ] }\n"),
			"events":  as("event-bus", bus), "worker": as("lambda", worker),
			"jobs": as("queue", queue, "connections: { events: [ { events: [thread-changed]"+got+" } ], worker: [ { message: { type: ThreadChanged } } ] }\n"),
		}
	}
	live := func(updates, function, api, entry string) dataCase {
		return dataCase{definitions: map[string]string{
			"people":     strings.Replace(poolYAML, "kind: user-pool\nname: people\ndescription: Everyone\n", "user-pool\ndata_classification: protected\n", 1),
			"live":       as("live-updates", updates, "user_pool: people\nscope: api\nfunction: may-listen\nchannels: { changes: { description: d, values: [account], message: { type: Changes } } }\n"),
			"may-listen": as("lambda", function), "api": as("lambda", api, to("live", entry))}}
	}
	with := func(c dataCase, want []string, says ...string) dataCase { c.want, c.says = want, says; return c }
	const lowered = ", " + states + "internal" + from + "protected" + because
	checkData(t, map[string]dataCase{
		"all the same":                  {events("internal", "internal", "internal", "internal", "", ""), nil, nil, nil},
		"the queue's function is above": {events("internal", "internal", "internal", "protected", "", ""), nil, nil, nil},
		"the queue's function is below": {events("internal", "internal", "protected", "internal", "", ""), nil, []string{"not-allowed error jobs.yaml connections.worker[0]"}, nil},
		"the table sends down":          {events("protected", "internal", "internal", "internal", "", ""), nil, []string{"not-allowed error threads.yaml connections.events[0]"}, []string{`from "threads" (threads.yaml, protected) to "events"`}},
		"one event is stated":           {events("protected", "internal", "internal", "internal", lowered, ""), nil, nil, nil},
		"the queue is below":            {events("protected", "protected", "internal", "internal", "", ""), nil, []string{"not-allowed error jobs.yaml connections.events[0]"}, []string{`from "events" (events.yaml, protected) to "jobs"`}},
		"what it gets is stated":        {events("protected", "protected", "internal", "internal", "", lowered), nil, nil, nil},
		"sends down to pages":           with(live("internal", "protected", "protected", "profile: send"), []string{"not-allowed error api.yaml connections.live[0]"}),
		"sends down, stated":            with(live("internal", "protected", "protected", "profile: send"+lowered), nil),
		"only its address":              with(live("internal", "protected", "protected", "profile: address"), nil),
		"its address, and stated":       with(live("internal", "protected", "protected", "profile: address"+lowered), []string{"statement-unused error api.yaml connections.live[0].data_classification"}, "no data goes along the connection"),
		"who may listen is below":       with(live("protected", "internal", "protected", "profile: send"), []string{"not-allowed error live.yaml function"}, `each request to listen takes data from "live" (live.yaml, protected) to "may-listen"`),
	})
}

func TestALoginForTests(t *testing.T) {
	pool := strings.Replace(testedPool, "kind: user-pool\nname: people\ndescription: Everyone\n", "user-pool\ndata_classification: protected\n", 1)
	project := func(tests, login string) dataCase {
		return dataCase{files: map[string]string{"api/openapi.yaml": loginText}, definitions: map[string]string{
			"people": pool, "mail": as("lambda", "protected"), "me": as("lambda", "protected"), "core": as("http-api", "protected", "openapi: api/openapi.yaml\n"),
			"web": as("s3-bucket", "public", "served_by: site\n"), "site": as("cdn", "public", to("web", "")),
			"seen": as("browser-tests", tests, "connections: { site: [{}], people: [ { test_login: tester"+login+" } ] }\n")}}
	}
	with := func(c dataCase, want []string, says ...string) dataCase { c.want, c.says = want, says; return c }
	const at = "error seen.yaml connections.people[0]"
	noAPI := project("internal", "")
	delete(noAPI.definitions, "core")
	delete(noAPI.definitions, "mail")
	delete(noAPI.definitions, "me")
	twoAPIs := project("internal", "") // the first of them has no classification, and what is said of it is ignored
	twoAPIs.definitions["area"] = as("live-updates", "", "user_pool: people\nscope: api\nfunction: may-listen\nchannels: { changes: { description: d, values: [account], message: { type: Changes } } }\n")
	twoAPIs.definitions["may-listen"] = as("lambda", "protected")
	twoAPIs.files["rdk/levels.yaml"] = "kind: policy/data-classification\nname: levels\ndescription: d\nfindings_by_kind: { live-updates: { not_classified: ignore, not_allowed: ignore }, browser-tests: { not_allowed: ignore }, http-api: { not_allowed: error } }\n"
	checkData(t, map[string]dataCase{
		"the page shows what the API says": with(project("internal", ""), []string{"not-allowed " + at}, `from "core" (core.yaml, protected) to "seen" (seen.yaml, internal)`),
		"the tests are prepared for it":    with(project("protected", ""), nil),
		"stated":                           with(project("internal", ", "+states+"internal"+from+"protected"+because), nil),
		"no API takes the login":           with(noAPI, nil),
		"one of two is not classified":     with(twoAPIs, []string{"not-allowed " + at}, `from "core" (core.yaml, protected) to "seen"`),
	})
}

// Tests that run all the time name each call, so their login carries nothing, also beside a site (DD-82).
func TestTestsThatRunAllTheTime(t *testing.T) {
	pool := strings.Replace(testedPool, "kind: user-pool\nname: people\ndescription: Everyone\n", "user-pool\ndata_classification: protected\n", 1)
	project := func(tests, site, call, login, visit string) map[string]string {
		return map[string]string{
			"people": pool, "mail": as("lambda", "protected"), "me": as("lambda", "protected"), "core": as("http-api", "protected", "openapi: api/openapi.yaml\n"),
			"web": as("s3-bucket", "public", "served_by: site\n"), "site": as("cdn", site, to("web", "")),
			"watch": as("scheduled-tests", tests, "connections: { site: [{"+visit+"}], core: [ { calls: [me]"+call+" } ], people: [ { test_login: tester"+login+" } ] }\n")}
	}
	files := map[string]string{"api/openapi.yaml": loginText}
	const lowered = states + "internal" + from + "protected" + because
	checkData(t, map[string]dataCase{
		"they are prepared for it":    {project("protected", "public", "", "", ""), files, nil, nil},
		"the call goes down":          {project("internal", "public", "", "", ""), files, []string{"not-allowed error watch.yaml connections.core[0]"}, []string{`from "core" (core.yaml, protected) to "watch" (watch.yaml, internal)`}},
		"the call is stated":          {project("internal", "public", ", "+lowered, "", ""), files, nil, nil},
		"a statement on the login":    {project("internal", "public", ", "+lowered, ", "+lowered, ""), files, []string{"statement-unused error watch.yaml connections.people[0].data_classification"}, nil},
		"the site goes down":          {project("public", "internal", ", "+states+"public"+from+"protected"+because, "", ""), files, []string{"open-to-everyone error site.yaml data_classification", "not-allowed error watch.yaml connections.site[0]"}, nil},
		"they have no classification": {project("", "public", "", "", ""), files, []string{"not-classified error watch.yaml data_classification"}, nil},
	})
}

// Nobody here can see the APIs of another project, so its login always needs a statement.
func TestALoginOfAnotherProject(t *testing.T) {
	project := func(entry string) map[string]string {
		_, pool, _ := strings.Cut(theirPoolYAML, "description: d\n")
		return map[string]string{"people": "external-user-pool\n" + pool, "web": as("s3-bucket", "public", "served_by: site\n"), "site": as("cdn", "public", to("web", "")),
			"seen": as("browser-tests", "internal", "connections: { site: [{}], people: [ { test_login: a"+entry+" } ] }\n")}
	}
	const at = " error seen.yaml connections.people[0]"
	checkData(t, map[string]dataCase{
		"nothing said":        {project(""), nil, []string{"not-allowed" + at}, []string{"rdk cannot see which data that is", "data_classification: internal\nclassification_reason: <"}},
		"stated, with no why": {project(", " + states + "internal"), nil, []string{"statement-no-reason" + at + ".data_classification"}, nil},
		"stated":              {project(", " + states + "internal" + because), nil, nil, nil},
		"stated too high":     {project(", " + states + "protected" + because), nil, []string{"not-allowed" + at}, nil},
	})
}

func TestStatementsOfTheProjectWithoutClassifications(t *testing.T) {
	files := apiWith("", "", callStates+"internal, ", false)
	all := dataFiles(files.definitions)
	maps.Copy(all, files.files)
	delete(all, "rdk/our-data.yaml")
	got, ds := foundIn(t, all)
	if !slices.Equal(got, []string{`policy-entry-unknown error api/openapi.yaml paths["/threads"].get.x-rdk-data-classification`}) || ds[0].At == 0 {
		t.Errorf("%q", got)
	}
}

// What a job was given goes to the functions of its steps, and what they answer comes back. Who starts an express job can
// have what comes of it.
func TestStepFunctions(t *testing.T) {
	steps := func(starter, job, worker, started, called, output, typ string) dataCase {
		return dataCase{
			definitions: map[string]string{
				"api":    as("lambda", starter, to("job", started)),
				"job":    as("stepfunction", job, "steps: workflows/job.yaml\ntype: "+typ+"\n", to("worker", called)),
				"worker": as("lambda", worker, output),
			},
			files: map[string]string{"workflows/job.yaml": "StartAt: Tidy\nStates:\n  Tidy: { Type: Task, x-rdk-function: worker, x-rdk-input: TidyJob, x-rdk-output: Tidied, End: true }\n"}}
	}
	with := func(c dataCase, want []string, says ...string) dataCase { c.want, c.says = want, says; return c }
	const (
		start, answer = "profile: start", "profile: answer"
		lowered       = states + "internal" + from + "protected" + because
		starts, calls = "not-allowed error api.yaml connections.job[0]", "not-allowed error job.yaml connections.worker[0]"
	)
	output := to("$output", lowered)
	checkData(t, map[string]dataCase{
		"all the same":                  steps("internal", "internal", "internal", start, "", "", "standard"),
		"started from above":            with(steps("protected", "internal", "internal", start, "", "", "standard"), []string{starts}, `from "api" (api.yaml, protected) to "job"`),
		"started from above, stated":    steps("protected", "internal", "internal", start+", "+lowered, "", "", "standard"),
		"started from below":            steps("internal", "protected", "protected", start, "", "", "standard"),
		"an express job answers":        with(steps("internal", "protected", "protected", start, "", "", "express"), []string{starts}, `from "job" (job.yaml, protected) to "api"`),
		"an express answer, stated":     steps("internal", "protected", "protected", start+", "+lowered, "", "", "express"),
		"a step answered from above":    with(steps("protected", "internal", "internal", answer, "", "", "standard"), []string{starts}),
		"a step answered from below":    steps("internal", "protected", "protected", answer, "", "", "standard"),
		"a function below":              with(steps("internal", "protected", "internal", start, "", "", "standard"), []string{calls}, `from "job" (job.yaml, protected) to "worker"`),
		"a function below, stated":      steps("internal", "protected", "internal", start, lowered, "", "standard"),
		"a function above":              with(steps("internal", "internal", "protected", start, "", "", "standard"), []string{calls}, `from "worker" (worker.yaml, protected) to "job"`),
		"a function above, its $output": steps("internal", "internal", "protected", start, "", output, "standard"),
	})
	t.Run("a table that a step uses without a function", func(t *testing.T) {
		uses := func(job, table, profile, stated string) dataCase {
			return dataCase{
				definitions: map[string]string{
					"job":  as("stepfunction", job, "steps: workflows/job.yaml\n", to("rows", "profile: "+profile+stated)),
					"rows": as("dynamodb-table", table, ""),
				},
				files: map[string]string{"workflows/job.yaml": "StartAt: Look\nStates:\n  Look: { Type: Task, x-rdk-connection: rows, Resource: 'arn:aws:states:::dynamodb:getItem', Arguments: { Key: { PK: { S: a } } }, End: true }\n"}}
		}
		const rows = "not-allowed error job.yaml connections.rows[0]"
		checkData(t, map[string]dataCase{
			"all the same":         uses("internal", "internal", "read-write", ""),
			"reads from above":     with(uses("internal", "protected", "read-only", ""), []string{rows}, `from "rows" (rows.yaml, protected) to "job"`),
			"reads, stated":        uses("internal", "protected", "read-only", ", "+lowered),
			"writes what is above": with(uses("protected", "internal", "read-write", ""), []string{rows}, `from "job" (job.yaml, protected) to "rows"`),
		})
	})
	t.Run("a schedule", func(t *testing.T) { // whose message is text of the repository
		c := steps("protected", "protected", "protected", start, "", "", "standard")
		c.definitions["nightly"] = "schedule\ntime: \"03:30\"\ntime_zone: Pacific/Auckland\n" + to("job", "message: { a: b }")
		checkData(t, map[string]dataCase{"has no data": c})
	})
}
