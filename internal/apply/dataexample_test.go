package apply

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// mailLike is a project of the shape of the design's example, a mail app's core. Each text here is invented.
// Its statements are in curly brackets of their own, for the test to take out.
func mailLike() (definitions map[string]string, files map[string]string) {
	const ids = "data_classification: internal, classification_lowered_from: protected, classification_reason: Only the IDs of threads"
	const stores = "main: [ { profile: read-write } ], files: [ { profile: read-write } ]"
	const document = `openapi: 3.1.0
info: { title: t, version: "1" }
x-rdk-function: mailbox
security: [{ login: [api] }]
components:
  securitySchemes:
    aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam }
    login: { type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people }
    anyone: { type: http, scheme: none, x-rdk-auth: open, description: An app asks before anyone can log in }
paths:
  /threads:
    get: { operationId: listThreads, responses: { "200": { description: d } } }
  /messages:
    post: { operationId: addMessage, x-rdk-function: ingest, security: [{ aws: [] }], responses: { "204": { description: d } } }
  /rows:
    post: { operationId: makeRows, x-rdk-function: made-up-rows, security: [{ aws: [] }], responses: { "204": { description: d } } }
  /clients/{name}:
    get:
      operationId: getClient
      x-rdk-function: clients
      x-rdk-data-classification: public
      x-rdk-classification-lowered-from: [protected, internal]
      x-rdk-classification-reason: Only the names of apps, before anyone logs in
      security: [{ anyone: [] }]
      parameters: [ { name: name, in: path, required: true, schema: { type: string } } ]
      responses: { "200": { description: d } }
`
	defs := map[string]string{
		"main":         as("dynamodb-table", "protected"),
		"files":        as("s3-bucket", "protected"),
		"people":       strings.Replace(testedPool, "kind: user-pool\nname: people\ndescription: Everyone\n", "user-pool\ndata_classification: protected\n", 1),
		"live":         as("live-updates", "internal", "user_pool: people\nscope: api\nfunction: may-listen\nchannels: { changes: { description: d, values: [account], message: { type: Changes } } }\n"),
		"core":         as("http-api", "protected", "openapi: api/openapi.yaml\n"),
		"mailbox":      as("lambda", "protected", "connections: { "+stores+", live: [ { profile: send, "+ids+" } ] }\n"),
		"ingest":       as("lambda", "protected", "connections: { "+stores+", live: [ { profile: send, "+ids+" } ] }\n"),
		"made-up-rows": as("lambda", "protected", "connections: { "+stores+" }\n"),
		"may-listen":   as("lambda", "protected", "connections: { main: [ { profile: read-only } ] }\n"),
		"clients":      as("lambda", "internal", "connections: { people: [ { apps: [web] } ], live: [ { profile: address } ] }\n"),
		"smoke": as("deploy-tests", "internal", "connections: { core: [ { calls: [listThreads, makeRows], data_classification: internal, classification_lowered_from: protected, classification_reason: Only rows that the test made up } ],"+
			" people: [ { test_login: tester } ] }\n"),
	}
	return defs, map[string]string{"api/openapi.yaml": document}
}

// The design worked this example out by hand: 11 classifications and 4 statements are enough, and all are needed.
func TestTheDesignsExample(t *testing.T) {
	definitions, files := mailLike()
	project := func(change func(path, text string) string) map[string]string {
		all := dataFiles(definitions)
		maps.Copy(all, files)
		for path, text := range all {
			all[path] = change(path, text)
		}
		return all
	}
	whole := project(func(_, text string) string { return text })
	classified, stated := 0, 0
	for path, text := range whole {
		if strings.HasPrefix(path, "rdk/") && strings.Contains(text, "\ndata_classification: ") {
			classified++
		}
		stated += strings.Count(text, "classification_reason: ") + strings.Count(text, "x-rdk-classification-reason: ")
	}
	if classified != 11 || stated != 4 {
		t.Errorf("%d classifications and %d statements, and the design says 11 and 4", classified, stated)
	}
	if got, ds := foundIn(t, whole); len(got) > 0 {
		t.Fatalf("%q\n%+v", got, ds)
	}
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"rdk/mailbox.yaml", []string{"not-allowed error mailbox.yaml connections.live[0]"}},
		{"rdk/ingest.yaml", []string{"not-allowed error ingest.yaml connections.live[0]"}},
		{"rdk/smoke.yaml", []string{"not-allowed error smoke.yaml connections.core[0]"}},
		{"api/openapi.yaml", []string{`not-allowed error api/openapi.yaml paths["/clients/{name}"].get`, `open-to-everyone error api/openapi.yaml paths["/clients/{name}"].get`}},
	} {
		without := project(func(path, text string) string {
			if path != tc.path {
				return text
			}
			if path == "api/openapi.yaml" {
				lines := strings.Split(text, "\n")
				return strings.Join(slices.DeleteFunc(lines, func(l string) bool { return strings.Contains(l, "classification") }), "\n")
			}
			before, rest, _ := strings.Cut(text, ", data_classification: ")
			_, after, _ := strings.Cut(rest, " }")
			return before + " }" + after
		})
		if got, _ := foundIn(t, without); !slices.Equal(got, tc.want) {
			t.Errorf("without that of %s: %q, want %q", tc.path, got, tc.want)
		}
	}
}
