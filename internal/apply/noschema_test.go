package apply

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const needSchemas = "kind: policy/schemas\nname: our-schemas\ndescription: d\n"

// unnamed is the project of schemaFiles where nothing names a schema.
func unnamed(more map[string]string) map[string]string {
	files := schemaFiles(map[string]string{
		"rdk/jobs.yaml":    queueYAML("jobs", "worker", "Job"),
		"rdk/daily.yaml":   scheduleYAML("daily", atHalfPast, `jobs: [{ message: { no: matter } }]`),
		"rdk/sender.yaml":  lambdaYAMLNamed("sender") + "connections: { jobs: [{}] }\n",
		"rdk/table.yaml":   tableSending(`reshape: { no: "${new.matter}" }`),
		"rdk/orders.yaml":  queueWith("orders", "worker", "message: { type: Order }") + "  events: [{ events: [placed] }]\n",
		"rdk/untyped.yaml": "",
	})
	maps.Copy(files, more)
	maps.DeleteFunc(files, func(_, text string) bool { return text == "" })
	return files
}

// Every connection, and every other place, that could name a schema and does not is found.
func TestAPlaceWithoutASchema(t *testing.T) {
	all := []string{
		"no-schema error daily.yaml connections.jobs[0]", "no-schema error jobs.yaml connections.worker[0]", "no-schema error orders.yaml connections.worker[0]",
		"no-schema error sender.yaml input", "no-schema error sender.yaml output", "no-schema error sender.yaml connections.jobs[0]", "no-schema error table.yaml connections.events[0]",
	}
	but := func(level string, files ...string) []string { // all, with another level for those of some files
		var out []string
		for _, f := range all {
			if slices.ContainsFunc(files, func(file string) bool { return strings.Contains(f, " "+file+".yaml ") }) {
				if level == "" {
					continue
				}
				f = strings.Replace(f, " error ", " "+level+" ", 1)
			}
			out = append(out, f)
		}
		return out
	}
	const except = "exceptions: [{ resource: sender, finding: no_schema, level: ignore, reason: It is replaced next month }]\n"
	for name, tc := range map[string]struct {
		policy string
		more   map[string]string
		want   []string
	}{
		"no policy":    {"", nil, nil},
		"ignored":      {"findings: { no_schema: ignore }\n", nil, nil},
		"an error":     {"findings: { no_schema: error }\n", nil, all},
		"a warning":    {"findings: { no_schema: warning }\n", nil, but("warning", "daily", "jobs", "orders", "sender", "table")},
		"for a kind":   {"findings: { no_schema: error }\nfindings_by_kind: { queue: { no_schema: ignore } }\n", nil, but("", "jobs", "orders")},
		"an exception": {"findings: { no_schema: error }\n" + except, nil, but("", "sender")},
		// Each side is looked at by itself.
		"only the sender does":   {"findings_by_kind: { queue: { no_schema: error } }\n", map[string]string{"rdk/sender.yaml": lambdaYAMLNamed("sender") + "connections: { jobs: [{ schemas: [index] }] }\n"}, []string{all[1], all[2]}},
		"only the receiver does": {"findings_by_kind: { schedule: { no_schema: error } }\n", map[string]string{"rdk/jobs.yaml": queueWith("jobs", "worker", "schemas: [index, sweep]")}, []string{all[0]}},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.policy != "" {
				tc.more = maps.Clone(tc.more)
				if tc.more == nil {
					tc.more = map[string]string{}
				}
				tc.more["rdk/our-schemas.yaml"] = needSchemas + tc.policy
			}
			got, ds := foundIn(t, unnamed(tc.more))
			slices.Sort(got)
			want := slices.Sorted(slices.Values(tc.want))
			if !slices.Equal(got, want) {
				t.Fatalf("got  %q\nwant %q", got, want)
			}
			says := map[string]string{"only the sender does": "what sends to the queue names index", "only the receiver does": "the queue's function takes index, sweep"}[name]
			if text := ""; says != "" {
				for _, d := range ds {
					text += d.Summary + "\n" + d.Hint + "\n"
				}
				if !strings.Contains(text, says) || !strings.Contains(text, "add schemas: [index]") {
					t.Errorf("no %q in\n%s", says, text)
				}
			}
			for _, d := range ds {
				if d.Code == diag.CodeNoSchema && (d.Hint == "" || d.At == 0 && strings.HasPrefix(d.Field, "connections")) {
					t.Errorf("%+v", d)
				}
			}
		})
	}
}

func TestStepsAndChannelsWithoutASchema(t *testing.T) {
	need := map[string]string{"rdk/our-schemas.yaml": needSchemas + "findings_by_kind: { stepfunction: { no_schema: warning }, live-updates: { no_schema: error } }\n"}
	got, ds := foundIn(t, jobFiles(need))
	if len(got) != 6 || got[0] != "no-schema warning workflows/close.yaml States.AskOwner.x-rdk-input" || !strings.Contains(ds[0].Hint, "x-rdk-input-schema: <name>") || ds[0].At == 0 {
		t.Errorf("%q\n%+v", got, ds)
	}
	got, ds = foundIn(t, liveFiles(need))
	if len(got) != 1 || got[0] != "no-schema error live.yaml channels.changes.message" || !strings.Contains(ds[0].Summary, "Changes") {
		t.Errorf("%q\n%+v", got, ds)
	}
}

// A type of AWS's, such as the event of a bucket, has no schema, and nor does what a function gets from an API.
func TestWhereNoSchemaCanBe(t *testing.T) {
	files := map[string]string{"go.mod": goModText, "rdk/our-schemas.yaml": needSchemas + "findings: { no_schema: error }\n",
		"rdk/thumbs.yaml": "kind: lambda\nname: thumbs\ndescription: d\ninput: { aws: S3Event }\noutput: { aws: EventBridgeEvent }\nconnections: { photos: [{}] }\n", "rdk/photos.yaml": photosYAML,
		"rdk/core.yaml": apiYAML, "api/openapi.yaml": apiText, "rdk/mail.yaml": behindAnAPI("mail")}
	if got, ds := foundIn(t, files); len(got) > 0 {
		t.Errorf("%q\n%+v", got, ds)
	}
}

func TestMistakesInThePoliciesForSchemas(t *testing.T) {
	except := func(resource string) string {
		return "exceptions: [{ resource: " + resource + ", finding: no_schema, level: ignore, reason: It is replaced next month }]\n"
	}
	for name, tc := range map[string]struct {
		policy, more string
		code, says   string
	}{
		"nothing in it":              {"", "", diag.CodeMissingField, "says nothing"},
		"a kind that never names":    {"findings_by_kind: { cdn: { no_schema: error } }\n", "", diag.CodeFindingLevelUnused, "never names a schema"},
		"a kind that is not there":   {"findings_by_kind: { que: { no_schema: error } }\n", "", diag.CodeFindingLevelUnused, `no kind "que"`},
		"no such resource":           {except("sendr"), "", diag.CodeFindingLevelUnused, `did you mean "sender"?`},
		"one that never names":       {except("events"), "", diag.CodeFindingLevelUnused, `of the kind "event-bus"`},
		"one with nothing to accept": {except("worker"), "", diag.CodeFindingLevelUnused, "names a schema wherever it can"},
		"twice":                      {"findings: { no_schema: error }\n", "findings: { no_schema: warning }\n", diag.CodeFindingLevelDuplicate, "also set in"},
		"another finding":            {"findings: { not_allowed: error }\n", "", diag.CodeUnknownField, "not_allowed"},
	} {
		t.Run(name, func(t *testing.T) {
			files := unnamed(map[string]string{"rdk/our-schemas.yaml": needSchemas + tc.policy})
			if tc.more != "" {
				files["rdk/more.yaml"] = strings.Replace(needSchemas, "our-schemas", "more", 1) + tc.more
			}
			_, ds := foundIn(t, files)
			if i := slices.IndexFunc(ds, func(d diag.Diagnostic) bool { return d.Code == tc.code }); i < 0 || !strings.Contains(ds[i].Summary, tc.says) {
				t.Errorf("no %s with %q in %+v", tc.code, tc.says, ds)
			}
		})
	}
}

// The policy can be one that several repositories share.
func TestASharedPolicyForSchemas(t *testing.T) {
	const copied = "rdk-fetched/house-rules/messages.yaml"
	project := func(shared string, more map[string]string) map[string]string {
		files := unnamed(map[string]string{"rdk/house-rules.yaml": rulesYAML, copied: strings.Replace(needSchemas, "our-schemas", "messages", 1) + shared})
		files[rulesRecord] = recordOf(files, "house-rules", "https://github.com/acme/rdk-policies", "v1.2.0")
		maps.Copy(files, more)
		return files
	}
	const strict = "findings_by_kind: { schedule: { no_schema: error } }\n"
	if got, ds := foundIn(t, project(strict, nil)); !slices.Equal(got, []string{"no-schema error daily.yaml connections.jobs[0]"}) {
		t.Errorf("%q\n%+v", got, ds)
	}
	own := map[string]string{"rdk/our-schemas.yaml": needSchemas + "findings_by_kind: { schedule: { no_schema: ignore } }\n"}
	if got, ds := foundIn(t, project(strict, own)); len(got) > 0 {
		t.Errorf("%q\n%+v", got, ds)
	}
	own["rdk/our-schemas.yaml"] = needSchemas + "exceptions: [{ resource: daily, finding: no_schema, level: warning, reason: It is replaced next month }]\n"
	if got, ds := foundIn(t, project(strict, own)); !slices.Equal(got, []string{"no-schema warning daily.yaml connections.jobs[0]"}) {
		t.Errorf("%q\n%+v", got, ds)
	}
	_, ds := foundIn(t, project("exceptions: [{ resource: daily, finding: no_schema, level: ignore, reason: It is replaced next month }]\n", nil))
	if len(ds) != 1 || ds[0].Code != diag.CodeFetchedUnusable || !strings.Contains(ds[0].Hint, "policy/schemas of its own") {
		t.Errorf("%+v", ds)
	}
}
