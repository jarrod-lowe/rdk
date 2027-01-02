package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/sharedpolicies"
)

// theClassificationsWork applies what the README has of data classifications, with the one definition that it only names.
func theClassificationsWork(t *testing.T, readme string, files map[string]string) {
	t.Helper()
	if len(files) != 14 {
		t.Fatalf("found %d files, want 14: the README's examples of classifications are not where this test looks", len(files))
	}
	for _, f := range []string{"our-data.yaml", "diary.yaml", "our-levels.yaml", "our-exceptions.yaml", "count-words.yaml"} {
		if files["rdk/"+f] == "" || !strings.Contains(readme, "`"+f+"`") {
			t.Errorf("the README has no example that it says is %s", f)
		}
	}
	work := t.TempDir()
	writeFiles(t, work, files)
	for _, w := range applyNew(t, work).Warnings {
		if w.Code != diag.CodeNoEnvironments && w.Code != diag.CodeGoModIncomplete { // the other project here has the modules
			t.Errorf("the README's classifications have a warning: %v", w)
		}
	}
}

// theSchemasWork makes a project of what the README has of schemas, with what it only names, and returns the README without
// that part.
func theSchemasWork(t *testing.T, readme string) string {
	t.Helper()
	const heading = "\n## Describe data once, with a schema\n"
	before, part, found := strings.Cut(readme, heading)
	part, after, ends := strings.Cut(part, "\n## ")
	var blocks []string
	for _, m := range regexp.MustCompile("(?ms)^ *```(?:yaml|go)\n(.*?)^ *```$").FindAllStringSubmatch(part, -1) {
		blocks = append(blocks, m[1])
	}
	if !found || !ends || len(blocks) != 13 {
		t.Fatalf("found %d examples of schemas, want 13: they are not where this test looks", len(blocks))
	}
	order, address, contact, contactType, ourSchemas := blocks[0], blocks[1], blocks[2], blocks[3], blocks[4]
	method, call, sends, sending, several, document := blocks[5], blocks[6], blocks[7], blocks[8], blocks[9], blocks[10]
	warehouse, tracking := blocks[11], regexp.MustCompile(`(?m)^   `).ReplaceAllString(blocks[12], "")
	job := func(task string) string {
		return "description: d\ntype: object\nrequired: [task]\nproperties: { task: { const: " + task + " } }\n"
	}
	work := t.TempDir()
	files := map[string]string{
		"go.mod":                       "module github.com/acme/notes\n\ngo 1.26\n",
		"schemas/order-to-review.yaml": order,
		"schemas/address.yaml":         address,
		"schemas/contact.yaml":         contact,
		"rdk/our-schemas.yaml":         ourSchemas,
		"rdk/our-data.yaml": "kind: policy/data-classification\nname: our-data\ndescription: d\nclassifications:\n" +
			"  internal: { description: d, regions: anywhere, can_become: [protected] }\n  protected: { description: d, regions: anywhere }\n",
		"rdk/warehouse.yaml":       warehouse,
		"rdk/tracking.yaml":        "kind: queue\nname: tracking\ndescription: d\n" + tracking,
		"rdk/parcels.yaml":         "kind: lambda\nname: parcels\ndescription: d\n",
		"schemas/parcel-lost.yaml": job("lost"),
		"schemas/index-job.yaml":   job("index"),
		"schemas/remove-job.yaml":  job("remove"),
		"rdk/config.yaml":          "kind: config\nname: notes\n",
		"rdk/events.yaml":          "kind: event-bus\nname: events\ndescription: d\n",
		"rdk/orders.yaml": "kind: dynamodb-table\nname: orders\ndescription: d\nconnections:\n  events:\n    - event: order-needs-review\n" +
			"      filter: { new: { orderId: [{ exists: true }] } }\n      schemas: [order-to-review]\n      reshape: { orderId: \"${new.orderId}\" }\n",
		"rdk/reviews.yaml":             "kind: queue\nname: reviews\ndescription: d\nconnections:\n  events: [{ events: [order-needs-review] }]\n  review: [{ schemas: [order-to-review] }]\n",
		"rdk/importer.yaml":            sends,
		"handlers/importer/handler.go": sending,
		"rdk/review.yaml":              "kind: lambda\nname: review\ndescription: d\n",
		"rdk/work.yaml":                "kind: queue\nname: work\ndescription: d\n" + several,
		"rdk/indexer.yaml":             "kind: lambda\nname: indexer\ndescription: d\n",
		"rdk/shop.yaml":                "kind: http-api\nname: shop\ndescription: d\nopenapi: api/openapi.yaml\n",
		"rdk/buy.yaml":                 "kind: lambda\nname: buy\ndescription: d\n",
		"api/openapi.yaml": "openapi: 3.1.0\ninfo: { title: t, version: '1' }\nx-rdk-function: buy\nsecurity: [{ aws: [] }]\npaths:\n  /customers:\n    post: { operationId: addCustomer, requestBody: { required: true, content: { application/json: { schema: { $ref: '#/components/schemas/Customer' } } } }, responses: { '204': { description: d } } }\n" +
			document + "  securitySchemes: { aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam } }\n",
		"handlers/buy/home.go": "package buy\n\nimport (\n\tapi \"github.com/acme/notes/rdk-managed/api/buy\"\n\t\"github.com/acme/notes/rdk-managed/schemas\"\n)\n\nfunc home(c api.Customer) *schemas.Address { return c.Home }\n\nvar _ = home\n",
		"handlers/review/reviews_queue.go": "package review\n\nimport (\n\t\"context\"\n\n\t\"github.com/acme/notes/rdk-managed/queue\"\n\t\"github.com/acme/notes/rdk-managed/schemas\"\n)\n\n" +
			strings.TrimSuffix(method, "\n") + " {\n\treturn nil\n}\n",
		"handlers/review/order.go": "package review\n\nimport \"github.com/acme/notes/rdk-managed/schemas\"\n\nfunc order(id string) (schemas.OrderToReview, error) {\n" + call + "\treturn order, err\n}\n",
		"handlers/review/order_test.go": "package review\n\nimport \"testing\"\n\nfunc TestOrder(t *testing.T) {\n" +
			"\tif o, err := order(\"1\"); err != nil || o.Type != \"order-needs-review\" || o.Delivery.Country != \"NZ\" {\n\t\tt.Error(o, err)\n\t}\n}\n",
	}
	sent := []byte(job("sent")) // what rdk fetch would get
	files["rdk-fetched/warehouse/parcel-sent.yaml"] = string(sent)
	files["rdk-fetched/warehouse/record.json"] = string(gitsource.NewRecord(gitsource.Source{URL: "https://github.com/acme/warehouse", Version: "v1.2.0"}, "c", map[string][]byte{"parcel-sent.yaml": sent}).Bytes())
	for file, text := range files { // one of its schemas has a classification, so everything needs one
		if strings.HasPrefix(file, "rdk/") && !strings.Contains(text, "kind: policy/") && !strings.Contains(text, "kind: config\n") && !strings.Contains(text, "kind: external-schemas\n") {
			files[file] = text + "data_classification: protected\n"
		}
	}
	writeFiles(t, work, files)
	result := applyNew(t, work)
	for _, w := range result.Warnings {
		if w.Code != diag.CodeNoEnvironments && w.Code != diag.CodeGoModIncomplete {
			t.Errorf("the README's schemas have a warning: %v", w)
		}
		if m := regexp.MustCompile(`(?m)^ *go (get .*)$`).FindStringSubmatch(w.Hint); m != nil {
			mustGo(t, work, nil, strings.Fields(m[1])...)
		}
	}
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...")
	mustGo(t, work, nil, "test", "./handlers/review")
	tree := readTree(t, work)
	if !strings.Contains(tree["rdk-managed/table-relay/tables/orders.json"], `"order-needs-review"`) {
		t.Error("rdk does not fill in the event's type")
	}
	if !strings.Contains(tree["rdk-managed/schemas/types.go"], contactType) {
		t.Errorf("the type of contact is not that of the README:\n%s", tree["rdk-managed/schemas/types.go"])
	}
	for _, name := range []string{"WorkIndexJob", "WorkRemoveJob", "TrackingWarehouseParcelSent", "TrackingParcelLost"} {
		if !slices.ContainsFunc(slices.Collect(maps.Values(tree)), func(text string) bool { return strings.Contains(text, ") "+name+"(ctx ") }) {
			t.Errorf("no handler has the method %s", name)
		}
	}
	return before + "\n## " + after
}

// Someone new copies what the README shows. Its definitions together are a project that
// rdk takes, and with its Go files the function compiles, in the module that they import.
func TestTheReadmesExamplesWork(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	b = []byte(theSchemasWork(t, string(b)))
	files := map[string]string{
		"rdk/config.yaml": "kind: config\nname: notes\n",
		// A function's modules, in versions that were tried: the README's go get takes the newest.
		"go.mod": "module github.com/acme/notes\n\ngo 1.24\n\nrequire (\n\tgithub.com/aws/aws-sdk-go-v2 v1.51.2\n\tgithub.com/aws/aws-sdk-go-v2/config v1.34.3\n\tgithub.com/aws/aws-sdk-go-v2/service/s3 v1.119.3\n)\n",
	}
	// What rdk fetch would get for the README's client.
	files["rdk-fetched/mailer/openapi.json"] = `{"openapi": "3.1.0", "info": {"title": "t", "version": "1"}, "components": {"securitySchemes": {"aws": {"type": "http", "scheme": "aws4-hmac-sha256"}}},
"paths": {"/v1/letters/{type}": {"post": {"operationId": "sendLetter", "security": [{"aws": []}], "parameters": [{"name": "type", "in": "path", "required": true, "schema": {"type": "string"}}],
"requestBody": {"content": {"application/json": {"schema": {"type": "object"}}}}, "responses": {"200": {"description": "d"}}}}}}`
	// And of the shared policies.
	shared := []byte("kind: policy/lambda\nname: functions\ndescription: d\ndefaults:\n  timeout_seconds: { prod: 20 }\n")
	files["rdk-fetched/house-rules/functions.yaml"] = string(shared)
	files["rdk-fetched/house-rules/record.json"] = string(sharedpolicies.NewRecord(externalpolicies.Source{URL: "https://github.com/acme/rdk-policies", Version: "v1.2.0"}, "c", map[string][]byte{"functions.yaml": shared}).Bytes())
	for _, f := range []string{"mail", "old", "my-mail", "indexer", "review", "prices", "ask-owner", "erase-files"} { // the functions of the README's API, queues, schedule and step function, which it only describes
		files["rdk/"+f+".yaml"] = "kind: lambda\nname: " + f + "\ndescription: d\n"
	}
	classified := map[string]string{"rdk/config.yaml": "kind: config\nname: notes\n", "rdk/scratch.yaml": "kind: s3-bucket\nname: scratch\ndescription: d\n"}
	for name, text := range map[string]string{ // what the README's examples of classifications go to and are in, by its words
		"counts":   "s3-bucket\nname: counts\ndescription: d\ndata_classification: internal\n",
		"apps":     "lambda\nname: apps\ndescription: d\ndata_classification: internal\n",
		"redact":   "lambda\nname: redact\ndescription: d\ndata_classification: protected\n",
		"reranker": "ai-model\nname: reranker\ndescription: d\ndata_classification: protected\nmodel: cohere.rerank-v3-5:0\nregion: us-west-2\n",
		"core":     "http-api\nname: core\ndescription: d\ndata_classification: internal\nopenapi: api/openapi.yaml\n",
	} {
		classified["rdk/"+name+".yaml"] = "kind: " + text
	}
	classified["go.mod"] = files["go.mod"]
	classified["api/openapi.yaml"] = `openapi: 3.1.0
info: { title: t, version: "1" }
security: [{ aws: [] }]
components:
  securitySchemes:
    aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam }
    anyone: { type: http, scheme: none, x-rdk-auth: open, description: An app asks before a login }
paths:
  /v1/days: { get: { operationId: listDays, x-rdk-function: redact, responses: { "200": { description: d } } } }
`
	name := regexp.MustCompile(`(?m)^name: (\S+)$`)
	declares := regexp.MustCompile(`(?m)^type (\w+) struct`)
	for _, m := range regexp.MustCompile("(?ms)^( *)```(yaml|go)\n(.*?)^ *```$").FindAllStringSubmatch(string(b), -1) {
		text := regexp.MustCompile(`(?m)^`+m[1]).ReplaceAllString(m[3], "")
		var file string
		if strings.HasPrefix(text, "kind: policy/data-classification\n") || strings.Contains(text, "\ndata_classification: ") {
			// In this project everything else would need one too, so they are one of their own.
			classified["rdk/"+name.FindStringSubmatch(text)[1]+".yaml"] = text
			continue
		}
		if more, ok := strings.CutPrefix(text, "paths:\n"); ok && strings.Contains(text, "x-rdk-data-classification:") {
			classified["api/openapi.yaml"] += more + "      parameters: [ { name: name, in: path, required: true, schema: { type: string } } ]\n      responses: { \"200\": { description: d } }\n"
			continue
		}
		if strings.HasPrefix(text, "connections:\n  $output:\n") {
			classified["rdk/redact.yaml"] += text
			continue
		}
		if strings.HasPrefix(text, "connections:\n  $logs:\n") { // one more of the same function, after its $output
			classified["rdk/redact.yaml"] += strings.TrimPrefix(text, "connections:\n")
			continue
		}
		if more, ok := strings.CutPrefix(text, "paths:\n"); ok { // what the API's document has as well
			paths, schemes, found := strings.Cut(more, "components:\n  securitySchemes:\n")
			document := files["api/openapi.yaml"]
			if !found || !strings.Contains(document, "\npaths:\n") || !strings.Contains(document, "\n  securitySchemes:\n    aws:") {
				t.Fatal("an example of a part does not fit the document")
			}
			files["api/openapi.yaml"] = strings.Replace(document, "\npaths:\n", "\npaths:\n"+paths, 1) + schemes
			continue
		}
		// What a definition has as well, or in place of what it had.
		if strings.HasPrefix(text, "cors_origins:\n") || strings.HasPrefix(text, "connections:\n  public: [{ name: api }]\n") {
			files["rdk/core.yaml"] += text
			continue
		}
		if strings.HasPrefix(text, "delays:\n") { // and the line for the queue, which the README has in words
			files["rdk/queues.yaml"] += text
			files["rdk/index-mail.yaml"] += "delay_policy: settle\n"
			continue
		}
		if strings.HasPrefix(text, "connections:\n  site-files:") { // the site's bucket, and its name
			const bucket = "connections:\n  site-files:\n    - {}\n"
			if !strings.Contains(files["rdk/site.yaml"], bucket) || !strings.Contains(text, "[{ name: app }]") {
				t.Fatal("the example of a site's name does not fit that of the site")
			}
			files["rdk/site.yaml"] = strings.Replace(files["rdk/site.yaml"], bucket, text, 1)
			continue
		}
		if strings.HasPrefix(text, "subscribe_permissions:\n") {
			files["rdk/events.yaml"] += text
			continue
		}
		if strings.HasPrefix(text, "lock:\n") {
			files["rdk/files.yaml"] += text
			continue
		}
		if strings.HasPrefix(text, "test_logins:\n") || strings.HasPrefix(text, "connections:\n  public:") {
			if strings.Contains(files["rdk/people.yaml"], "\ntest_logins:\n") { // one more
				text = strings.TrimPrefix(text, "test_logins:\n")
			}
			files["rdk/people.yaml"] += text
			continue
		}
		if strings.HasPrefix(text, "bucket:") || strings.HasPrefix(text, "settings_source:") {
			files["rdk/web.yaml"] += text
			continue
		}
		if smoke, _, found := strings.Cut(files["rdk/smoke.yaml"], "connections:\n"); found && strings.HasPrefix(text, "connections:\n") {
			files["rdk/smoke.yaml"] = smoke + text
			continue
		}
		if strings.HasPrefix(text, "environments:\n") { // of a deployment file, whose environments the README only names
			deployment := "rdk/deployments/github.com/acme/notes.yaml"
			if topic := regexp.MustCompile(`(?m)^    alarm_topic: .*\n`).FindString(text); topic != "" { // what every environment has as well
				files[deployment] = strings.ReplaceAll(files[deployment], "    region: ap-southeast-2\n", "    region: ap-southeast-2\n"+topic)
				continue
			}
			files[deployment] = "github: { repository_id: \"2\", owner_id: \"1\" }\naws: { accounts: { workloads-dev: \"123456789012\", workloads-prod: \"210987654321\" } }\n" + text
			for env, kind := range map[string]string{"test": "dev", "prod": "prod"} {
				files["rdk/"+env+".yaml"] = "kind: environment\nname: " + env + "\ndescription: d\ntype: " + kind + "\naccount: workloads-prod\n"
			}
			continue
		}
		if strings.HasPrefix(text, "  Remember:\n") { // a step more, before the last, and what the README has in words of it
			const last, connections = "  Kept:\n", "\nconnections:\n"
			steps, definition := files["workflows/close-account.yaml"], files["rdk/close-account.yaml"]
			if strings.Count(steps, "\n"+last) != 1 || strings.Count(steps, "Default: Kept\n") != 1 || strings.Count(definition, connections) != 1 || !strings.Contains(string(b), "`answers: [{ profile: read-write }]`") || !strings.Contains(string(b), "`Default: Remember`") {
				t.Fatal("the example of a step that uses a table does not fit the steps")
			}
			files["workflows/close-account.yaml"] = strings.Replace(strings.Replace(steps, "\n"+last, "\n"+text+last, 1), "Default: Kept\n", "Default: Remember\n", 1)
			files["rdk/close-account.yaml"] = strings.Replace(definition, connections, connections+"  answers: [{ profile: read-write }]\n", 1)
			files["rdk/answers.yaml"] = "kind: dynamodb-table\nname: answers\ndescription: d\n"
			continue
		}
		if strings.HasPrefix(text, "starters:\n") {
			files["rdk/close-account.yaml"] += text
			continue
		}
		if strings.HasPrefix(text, "  Tell:\n") { // the only step of night-report.yaml
			if !strings.Contains(files["rdk/night-report.yaml"], "\nsteps: workflows/night-report.yaml\n") {
				t.Fatal("the example of a step that uses what rdk does not manage has no definition")
			}
			files["workflows/night-report.yaml"] = "StartAt: Tell\nStates:\n" + text
			continue
		}
		if strings.HasPrefix(text, "openapi:") {
			file = "api/openapi.yaml"
		} else if strings.HasPrefix(text, "StartAt: SayDone\n") {
			file = "workflows/check-order.yaml"
		} else if strings.HasPrefix(text, "StartAt:") {
			file = "workflows/close-account.yaml"
		} else if m[2] == "yaml" {
			file = "rdk/" + name.FindStringSubmatch(text)[1] + ".yaml"
		} else {
			dir := map[string]string{"savenote": "save-note", "mynotes": "my-notes", "showaccount": "show-account", "mail": "mail", "indexer": "indexer", "review": "review", "prices": "prices", "maylisten": "may-listen", "live": "live", "smoke_test": "smoke", "invite": "invite", "notify": "notify", "erasefiles": "erase-files", "takeanswer": "take-answer", "closeaccount": "close-account"}[regexp.MustCompile(`(?m)^package (\w+)$`).FindStringSubmatch(text)[1]]
			of := declares.FindStringSubmatch(text) // the file of a call, a queue, a schedule or a step has only a method
			if of == nil {
				of = []string{"", "a method of " + dir}
			}
			top := "handlers/"
			if dir == "smoke" {
				top, of = "deploy-tests/", []string{"", "a test"}
			}
			file = top + dir + "/" + map[string]string{"Note": "note_type.go", "Saved": "saved_type.go", "Handler": "handler.go", "IndexJob": "index_job_type.go", "OrderToReview": "order_to_review_type.go", "a method of review": "reviews_queue.go", "a method of mail": "get_thread_call.go", "a method of indexer": "index_mail_queue.go", "a method of prices": "refresh_prices_schedule.go", "NotesChanged": "notes_changed_type.go", "a method of notify": "signature.go", "a method of erase-files": "erase_files_step.go", "EraseJob": "erase_job_type.go", "Answer": "answer_type.go", "a method of may-listen": "notes_channel.go", "a test": "core_get_thread_call_test.go"}[of[1]]
		}
		if _, twice := files[file]; twice {
			t.Errorf("the README has two examples of %s", file)
		}
		if !strings.Contains(string(b), "`"+filepath.Base(file)+"`") && !strings.Contains(string(b), "`"+file+"`") {
			t.Errorf("the README does not say that an example is %s", file)
		}
		files[file] = text
	}
	if len(files) != 122 {
		t.Fatalf("found %d files, want 122: the README's examples are not where this test looks", len(files))
	}
	theClassificationsWork(t, string(b), classified)
	// Two types and the calls of ingest, which the README gives in words.
	files["handlers/take-answer/reply_type.go"] = "package takeanswer\n\ntype Reply struct {\n\tToken string `json:\"token\"`\n\tYes   bool   `json:\"yes\"`\n}\n"
	files["handlers/take-answer/taken_type.go"] = "package takeanswer\n\ntype Taken struct {\n\tTooLate bool `json:\"too_late\"`\n}\n"
	files["api/openapi.yaml"] = strings.Replace(files["api/openapi.yaml"], "\npaths:\n", `
paths:
  /types/{type}/accounts/{acct}/messages:prepare:
    # AWS takes a verb after a colon.
    x-lint-ignore: paths-kebab-case
    parameters:
      - { name: type, in: path, required: true, description: What kind of message, schema: { type: string, pattern: "^[a-z]+$", maxLength: 64 }, example: email }
      - { name: acct, in: path, required: true, description: The account, schema: { type: string, pattern: "^[a-z0-9]+$", maxLength: 64 }, example: a1 }
    post:
      operationId: prepareMessage
      summary: Begin to add a message
      tags: [threads]
      x-rdk-function: ingest
      security: [{ aws: [] }]
      responses:
        "204": { description: Ready }
        "403": { $ref: "#/components/responses/Forbidden" }
        "429": { $ref: "#/components/responses/TooMany" }
  /types/{type}/addresses:resolve:
    # As above.
    x-lint-ignore: paths-kebab-case
    parameters: [{ name: type, in: path, required: true, description: The kind of address, schema: { type: string, pattern: "^[a-z]+$", maxLength: 64 }, example: email }]
    post:
      operationId: resolveAddresses
      summary: Which account has an address
      tags: [threads]
      x-rdk-function: ingest
      security: [{ aws: [] }]
      responses:
        "204": { description: Found }
        "403": { $ref: "#/components/responses/Forbidden" }
        "429": { $ref: "#/components/responses/TooMany" }
`, 1)
	work := t.TempDir()
	writeFiles(t, work, files)
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	result, err := apply.Run(store, "golden")
	if err != nil {
		t.Fatal(err)
	}
	var get []string // the command that rdk prints
	for _, w := range result.Warnings {
		if m := regexp.MustCompile(`(?m)^ *go (get .*)$`).FindStringSubmatch(w.Hint); m != nil {
			get = strings.Fields(m[1])
		}
	}
	if get == nil {
		t.Fatalf("rdk does not say to run go get, as the README says: %v", result.Warnings)
	}
	mustGo(t, work, nil, get...)
	if !strings.Contains(readTree(t, filepath.Join(work, apply.ManagedDir))["README.md"], "`NOTES_BUCKET_NAME`") {
		t.Error("the function does not get the bucket's name in NOTES_BUCKET_NAME")
	}
	if test := readTree(t, filepath.Join(work, "deploy-tests"))["smoke/core_list_my_threads_call_test.go"]; !strings.Contains(test, "smoke.Core(t).LoggedInAs(smoke.PeopleTester(t)).ListMyThreads(") {
		t.Errorf("the test of a call that needs a login does not log in as the README says:\n%s", test)
	}
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...")
	mustGo(t, work, nil, "run", "./rdk-managed/build")
	// What someone copies also passes the check of the document.
	check := exec.Command(filepath.Join(work, apply.ManagedDir, "pipeline/code-checks.sh"), "openapi")
	check.Env = append(os.Environ(), "RUNNER_TEMP=", "GITHUB_ACTIONS=")
	if out, err := check.CombinedOutput(); err != nil {
		t.Errorf("the README's OpenAPI document does not pass its check: %v\n%s", err, out)
	}
	if out := mustGo(t, work, nil, "fmt", "./handlers/...", "./deploy-tests/..."); out != "" { // it names what it changed
		t.Errorf("the README's Go is not formatted: %s", out)
	}
}
