package apply

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/openapi"
)

const (
	apiYAML = "kind: http-api\nname: core\ndescription: d\nopenapi: api/openapi.yaml\n"
	apiText = `openapi: 3.1.0
info: { title: t, version: "1" }
x-rdk-function: mail
security: [{ aws: [] }]
components: { securitySchemes: { aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam } } }
paths:
  /threads:
    get: { operationId: listThreads, responses: { "200": { description: d } } }
    post: { operationId: addThread, responses: { "200": { description: d } } }
`
)

func behindAnAPI(name string) string {
	return "kind: lambda\nname: " + name + "\ndescription: d\n"
}

func limitedMail(from string) string {
	return behindAnAPI("mail") + `connections: { photos: [{}] }
limits:
  own:
    description: The caller's own
    values: { user: { from: ` + from + ` } }
    allow: { photos: [{ folder: "users/${user}" }] }
`
}

const (
	poolYAML = `kind: user-pool
name: people
description: Everyone
scopes: { api: Read your notes, spare: Not used }
clients:
  web: { description: The web app, return_to: ["https://app.example.com/callback"], log_out_to: ["https://app.example.com/"], scopes: [api] }
`
	loginScheme = "x-rdk-auth: token, x-rdk-user-pool: people"
)

// testedPool is poolYAML with a login for tests, whose tokens have the scope api.
const testedPool = poolYAML + "test_logins: { tester: { scopes: [api], description: Tests } }\n"

// loggedIn is tests with a call and the test login of a pool.
func loggedIn(pool, call string) string {
	return "kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { core: [{ calls: [" + call + "] }], " + pool + ": [{ test_login: tester }] }\n"
}

// loginText is apiText with a call that takes a login token, in line 10, for the function me.
var loginText = strings.Replace(apiText, "x-rdk-auth: iam }", "x-rdk-auth: iam }, login: { type: http, scheme: bearer, "+loginScheme+" }", 1) +
	`    put: { operationId: me, x-rdk-function: me, security: [{ login: [api] }], responses: { "200": { description: d } } }
`

// loginFiles is an API with calls for logins beside calls for roles, with changes.
func loginFiles(more map[string]string) map[string]string {
	files := apiFiles(map[string]string{"rdk/people.yaml": poolYAML, "rdk/me.yaml": behindAnAPI("me"), "api/openapi.yaml": loginText})
	for name, text := range more {
		files[name] = text
	}
	return files
}

func TestAnAPIWithLoginTokens(t *testing.T) {
	limited := strings.Replace(limitedMail("token.sub"), "name: mail", "name: me", 1)
	m := repoOf(t, loginFiles(map[string]string{"rdk/photos.yaml": photosYAML, "rdk/me.yaml": limited, "rdk/mail.yaml": limitedMail("caller.role")}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	in := moduleInputs(t, m.ReadFile, "core")
	if got := fmt.Sprint(in["routes"]); !strings.Contains(got, `PUT /threads:map[authorization:JWT function:me pool:people scope:${module.people.scopes["api"]}]`) {
		t.Error(got)
	}
	if got := fmt.Sprint(in["pools"]); got != "map[people:map[client_ids:${module.people.client_ids} issuer:${module.people.issuer} test_client_ids:${module.people.test_client_ids}]]" {
		t.Error(got)
	}
	// The function's own check has the scope as a token has it, with the project's name.
	code := ""
	for name, b := range m.Files() {
		if strings.HasPrefix(name, "rdk-managed/api/me/") && strings.HasSuffix(name, ".go") {
			code += string(b)
		}
	}
	if !strings.Contains(code, `"demo/api"`) || !strings.Contains(code, "httpapi.Token") {
		t.Errorf("the function does not check the scope:\n%s", code)
	}
}

func everyMistake(err error) (out []diag.Error) {
	_, _ = diag.MapDiagnostics(err, func(e diag.Error) diag.Error {
		out = append(out, e)
		return e
	})
	return out
}

func TestMistakesWithLoginTokens(t *testing.T) {
	doc := func(old, new string) map[string]string {
		return map[string]string{"api/openapi.yaml": strings.Replace(loginText, old, new, 1)}
	}
	for name, tt := range map[string]struct {
		files       map[string]string
		code, file  string
		line        int
		field, hint string
	}{
		"no scope":            {doc("login: [api]", "login: []"), diag.CodeAPICallToken, "api/openapi.yaml", 10, "", ""},
		"two scopes":          {doc("login: [api]", "login: [api, spare]"), diag.CodeAPICallToken, "api/openapi.yaml", 10, "", ""},
		"no such pool":        {doc("pool: people", "pool: poeple"), diag.CodeAPIUserPoolUnknown, "api/openapi.yaml", 5, "components.securitySchemes.login.x-rdk-user-pool", `"people"`},
		"no pool at all":      {map[string]string{"rdk/people.yaml": photosYAML}, diag.CodeAPIUserPoolUnknown, "api/openapi.yaml", 5, "", "kind: user-pool"},
		"another kind":        {doc("pool: people", "pool: mail"), diag.CodeAPIUserPoolUnknown, "api/openapi.yaml", 5, "", "people"},
		"no such scope":       {doc("login: [api]", "login: [admin]"), diag.CodePoolScopeUnknown, "api/openapi.yaml", 10, "", "api, spare"},
		"a token's scope":     {doc("login: [api]", "login: [demo/api]"), diag.CodePoolScopeUnknown, "api/openapi.yaml", 10, "", "without the project's"},
		"nobody's scope":      {doc("login: [api]", "login: [spare]"), diag.CodeAPIScopeNoClient, "api/openapi.yaml", 10, "", "rdk/people.yaml"},
		"both callers":        {doc("x-rdk-function: me, ", ""), diag.CodeFunctionCallersMixed, "api/openapi.yaml", 10, "", ""},
		"a role's limit":      {map[string]string{"rdk/photos.yaml": photosYAML, "rdk/me.yaml": strings.Replace(limitedMail("caller.role"), "name: mail", "name: me", 1)}, diag.CodeLimitInputMismatch, "me.yaml", 0, "limits.own.values.user.from", "token.sub"},
		"a role's own limit":  {map[string]string{"rdk/photos.yaml": photosYAML, "rdk/mail.yaml": limitedMail("token.sub")}, diag.CodeLimitInputMismatch, "mail.yaml", 0, "limits.own.values.user.from", "caller.role"},
		"a connection":        {map[string]string{"rdk/reader.yaml": lambdaYAMLNamed("reader") + "connections:\n  core:\n    - calls: [me]\n"}, diag.CodeConnectionCallToken, "reader.yaml", 0, "connections.core[0].calls[0]", "addThread, listThreads"},
		"a deployment's test": {map[string]string{"rdk/smoke.yaml": smoke("me")}, diag.CodeConnectionTestLoginMissing, "smoke.yaml", 0, "connections.core", "test_login"},
		"its other pool":      {map[string]string{"rdk/people.yaml": testedPool, "rdk/staff.yaml": strings.Replace(testedPool, "name: people", "name: staff", 1), "rdk/smoke.yaml": loggedIn("staff", "me")}, diag.CodeConnectionTestLoginMissing, "smoke.yaml", 0, "connections.core", "connect to people"},
		"a login of no name":  {map[string]string{"rdk/smoke.yaml": loggedIn("people", "me")}, diag.CodeConnectionTestLoginUnknown, "smoke.yaml", 0, "connections.people[0].test_login", "test_logins"},
		"nothing to call":     {map[string]string{"rdk/people.yaml": testedPool, "rdk/smoke.yaml": "kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { people: [{ test_login: tester }] }\n"}, diag.CodeConnectionNoCalls, "smoke.yaml", 0, "connections", "http-api"},
		"a function's login":  {map[string]string{"rdk/people.yaml": testedPool, "rdk/reader.yaml": lambdaYAMLNamed("reader") + "connections: { people: [{ test_login: tester }] }\n"}, diag.CodeConnectionCapabilityMissing, "reader.yaml", 0, "connections.people[0].test_login", "remove the connection"},
		"only tests' scope":   {map[string]string{"rdk/people.yaml": strings.Replace(testedPool, "scopes: [api], ", "", 1), "api/openapi.yaml": strings.Replace(loginText, "login: [api]", "login: [spare]", 1)}, diag.CodeAPIScopeNoClient, "api/openapi.yaml", 10, "", "rdk/people.yaml"},
		"on by definition":    {map[string]string{"rdk/people.yaml": testedPool + "allow_test_logins: true\n"}, diag.CodePoolTestLoginsPolicy, "people.yaml", 0, "allow_test_logins", "policy/user-pool"},
	} {
		_, err := Run(repoOf(t, loginFiles(tt.files)), "v")
		all := everyMistake(err)
		if len(all) != 1 {
			t.Errorf("%s: %v", name, err)
			continue
		}
		d := all[0]
		if d.Code != tt.code || !strings.HasSuffix(d.File, tt.file) || tt.line > 0 && d.At != tt.line || tt.field != "" && d.Field != tt.field || d.Hint == "" || !strings.Contains(d.Hint, tt.hint) {
			t.Errorf("%s: %+v", name, d)
		}
	}
	// Two pools in one API: both are there, so only the document's rule is broken.
	two := strings.Replace(loginText, loginScheme+" }", loginScheme+" }, staff: { type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: staff }", 1) +
		`    patch: { operationId: staffMe, x-rdk-function: me, security: [{ staff: [api] }], responses: { "200": { description: d } } }
`
	_, err := Run(repoOf(t, loginFiles(map[string]string{"api/openapi.yaml": two, "rdk/staff.yaml": strings.Replace(poolYAML, "name: people", "name: staff", 1)})), "v")
	if all := everyMistake(err); len(all) != 1 || all[0].Code != diag.CodeAPICallToken || all[0].Hint == "" {
		t.Errorf("two pools: %v", err)
	}
}

func apiFiles(more map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/core.yaml": apiYAML, "rdk/mail.yaml": behindAnAPI("mail"), "api/openapi.yaml": apiText}
	for name, text := range more {
		files[name] = text
	}
	return files
}

func TestAnAPI(t *testing.T) {
	m := repoOf(t, apiFiles(map[string]string{"rdk/reader.yaml": lambdaYAMLNamed("reader") + "connections:\n  core:\n    - calls: [listThreads]\n"}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	in := moduleInputs(t, m.ReadFile, "core")
	want := "map[GET /threads:map[authorization:AWS_IAM function:mail] POST /threads:map[authorization:AWS_IAM function:mail]]"
	if got := fmt.Sprint(in["routes"]); got != want {
		t.Error(got)
	}
	if got := fmt.Sprint(in["functions"]); got != "map[mail:${module.mail.function_arn}]" {
		t.Error(got)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "reader")); !strings.Contains(got, "CORE_URL:${module.core.aws_url}") {
		t.Error(got)
	}
}

// The document that the API publishes is in the repository for other projects, without rdk's words,
// and the function that answers with it has the same bytes.
func TestTheDocumentThatAnAPIPublishes(t *testing.T) {
	const file = "rdk-managed/openapi/core.json"
	m := repoOf(t, apiFiles(nil))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	published := fileText(t, m, file)
	if published != fileText(t, m, "rdk-managed/api/mail/openapi.json") {
		t.Error("the function has another document than the file")
	}
	if strings.Contains(published, "x-") || !strings.Contains(published, `"scheme": "aws4-hmac-sha256"`) || !strings.HasSuffix(published, "}\n") {
		t.Error(published)
	}
	if _, err := openapi.ParsePublished([]byte(published), file); err != nil {
		t.Error(err)
	}
	if got := moduleInputs(t, m.ReadFile, "core")["document_function"]; got != "mail" {
		t.Errorf("%v answers with it", got)
	}
	// It goes by the API's name, and with the API.
	delete(m.Files(), "rdk/core.yaml")
	m.Files()["rdk/notes.yaml"] = []byte(strings.Replace(apiYAML, "name: core", "name: notes", 1))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if has(m, file) || fileText(t, m, "rdk-managed/openapi/notes.json") != published {
		t.Error("the file did not follow the API's name")
	}
}

// messages is apiText with a call that has a type in its path.
var messages = apiText + `  /messages/{type}:
    post: { operationId: prepareMessage, parameters: [{ name: type, in: path, required: true, schema: { type: string } }], responses: { "200": { description: d } } }
`

func TestAConnectionToOneValue(t *testing.T) {
	const reader = "rdk/reader.yaml"
	connect := func(entry string) map[string]string {
		return apiFiles(map[string]string{"api/openapi.yaml": messages, reader: lambdaYAMLNamed("reader") + "connections:\n  core:\n    - " + entry + "\n"})
	}
	m := repoOf(t, connect("{ calls: [prepareMessage], where: { type: email } }"))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "reader")); !strings.Contains(got, "${module.core.execution_arn}/$default/POST/messages/email") || strings.Contains(got, "/messages/*") {
		t.Error(got)
	}
	for name, tt := range map[string]struct{ entry, code, field string }{
		"another variable":    {"{ calls: [prepareMessage], where: { kind: email } }", diag.CodeConnectionWhereVariable, "where.kind"},
		"a call without it":   {"{ calls: [prepareMessage, listThreads], where: { type: email } }", diag.CodeConnectionWhereVariable, "where.type"},
		"a wildcard":          {`{ calls: [prepareMessage], where: { type: "e*" } }`, diag.CodeFieldBadFormat, "where.type"},
		"two parts":           {"{ calls: [prepareMessage], where: { type: a/b } }", diag.CodeFieldBadFormat, "where.type"},
		"the directory above": {"{ calls: [prepareMessage], where: { type: .. } }", diag.CodeFieldBadFormat, "where.type"},
		"IAM's own variable":  {`{ calls: [prepareMessage], where: { type: "${aws:username}" } }`, "", "where.type"},
		"a list":              {"{ calls: [prepareMessage], where: { type: [email] } }", diag.CodeFieldNotString, "where.type"},
		"nothing in it":       {"{ calls: [prepareMessage], where: {} }", diag.CodeEmptyField, "where"},
		"no value":            {`{ calls: [prepareMessage], where: { type: "" } }`, "", "where.type"},
		"not a mapping":       {"{ calls: [prepareMessage], where: email }", diag.CodeFieldNotObject, "where"},
	} {
		_, err := Run(repoOf(t, connect(tt.entry)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || tt.code != "" && d.Code != tt.code || d.Field != "connections.core[0]."+tt.field || d.Hint == "" {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

func TestMistakesInAnAPI(t *testing.T) {
	for name, tt := range map[string]struct {
		files       map[string]string
		code, file  string
		line        int
		field, hint string
	}{
		"no document":         {map[string]string{"rdk/core.yaml": strings.Replace(apiYAML, "openapi.yaml", "other.yaml", 1)}, diag.CodeAPIDocumentUnreadable, "core.yaml", 0, "openapi", "create the file"},
		"an open call":        {map[string]string{"api/openapi.yaml": strings.Replace(apiText, "listThreads,", "listThreads, security: [],", 1)}, diag.CodeAPICallOpen, "api/openapi.yaml", 8, "", ""},
		"the document's path": {map[string]string{"api/openapi.yaml": strings.Replace(apiText, "/threads:", "/openapi.json:", 1)}, diag.CodeAPIPathReserved, "api/openapi.yaml", 8, "", "another path"},
		"a name that is made": {map[string]string{"api/openapi.yaml": apiText + "  /rest/{path+}:\n    get: { operationId: restPut }\n    x-amazon-apigateway-any-method: { operationId: rest }\n  /x: { get: { operationId: restPost, responses: { \"200\": { description: d } } } }\n"}, diag.CodeAPIName, "api/openapi.yaml", 12, "", ""},
		"no function":         {map[string]string{"api/openapi.yaml": strings.Replace(apiText, "function: mail", "function: mial", 1)}, diag.CodeAPIFunctionUnknown, "api/openapi.yaml", 8, "", `"mail"`},
		"another kind":        {map[string]string{"rdk/mail.yaml": "kind: s3-bucket\nname: mail\ndescription: d\n"}, diag.CodeAPIFunctionUnknown, "api/openapi.yaml", 8, "", "kind: lambda"},
		"two APIs":            {map[string]string{"rdk/zoo.yaml": strings.Replace(apiYAML, "core", "zoo", 1)}, diag.CodeAPIFunctionShared, "api/openapi.yaml", 8, "", "a function each"},
		"its own input":       {map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "input: { type: In }\n"}, diag.CodeAPIFunctionTypes, "mail.yaml", 0, "input", "remove input"},
		"AWS's output":        {map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "output: { aws: APIGatewayV2HTTPResponse }\n"}, diag.CodeAPIFunctionTypes, "mail.yaml", 0, "output", "remove output"},
		"not in the API":      {map[string]string{"rdk/other.yaml": behindAnAPI("other") + "output: { type: Out }\n"}, diag.CodeMissingField, "other.yaml", 0, "input", "x-rdk-function: other"},
		"no Go type":          {map[string]string{"api/openapi.yaml": strings.Replace(apiText, "listThreads,", "listThreads, parameters: [{ name: a-b, in: query, schema: { type: string } }, { name: a_b, in: query, schema: { type: string } }],", 1)}, diag.CodeAPIName, "api/openapi.yaml", 8, "", "change one"},
		"a token's limit":     {map[string]string{"rdk/photos.yaml": photosYAML, "rdk/mail.yaml": limitedMail("token.sub")}, diag.CodeLimitInputMismatch, "mail.yaml", 0, "limits.own.values.user.from", "caller.role"},
		"rows by a token": {map[string]string{"rdk/photos.yaml": photosYAML, "rdk/main.yaml": "kind: dynamodb-table\nname: main\ndescription: d\n",
			"rdk/mail.yaml": strings.NewReplacer("photos: [{}] }", "photos: [{}], main: [{}] }").Replace(limitedMail(`rows, in: main, partition: "LOGIN#${token.sub}", sort: "ID#${user}"`))}, diag.CodeLimitInputMismatch, "mail.yaml", 0, "limits.own.values.user.partition", "caller.role"},
		"an input's limit": {map[string]string{"rdk/photos.yaml": photosYAML, "rdk/mail.yaml": limitedMail("input.id")}, diag.CodeLimitInputMismatch, "mail.yaml", 0, "limits.own.values.user.from", "caller.role"},
		"too long":         {map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "timeout_seconds: 31\n"}, diag.CodeAPIFunctionTimeout, "mail.yaml", 0, "timeout_seconds", "30 or less"},
		"an unknown call":  {map[string]string{"rdk/reader.yaml": lambdaYAMLNamed("reader") + "connections:\n  core:\n    - calls: [listThread]\n"}, diag.CodeConnectionCallUnknown, "reader.yaml", 0, "connections.core[0].calls[0]", "addThread, listThreads"},
		"no calls":         {map[string]string{"rdk/reader.yaml": lambdaYAMLNamed("reader") + "connections:\n  core:\n    - calls: []\n"}, "", "reader.yaml", 0, "connections.core[0].calls", ""},
		"calls not said":   {map[string]string{"rdk/reader.yaml": lambdaYAMLNamed("reader") + "connections:\n  core: [{}]\n"}, "", "reader.yaml", 0, "connections.core[0].calls", ""},
		"a name of a part": {map[string]string{"rdk/core.yaml": strings.Replace(apiYAML, "api/openapi.yaml", "rdk/x.yaml", 1)}, diag.CodeFieldBadFormat, "core.yaml", 0, "openapi", "move the document"},
	} {
		_, err := Run(repoOf(t, apiFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || tt.code != "" && d.Code != tt.code || d.File != tt.file || d.At != tt.line || tt.field != "" && d.Field != tt.field || !strings.Contains(d.Hint, tt.hint) || d.Hint == "" {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// A function's timeout can come from a policy, for one type of environment.
func TestATimeoutFromAPolicy(t *testing.T) {
	files := apiFiles(map[string]string{
		"rdk/dev.yaml":  envYAML("dev", "dev", "dev"),
		"rdk/slow.yaml": "kind: policy/lambda\nname: slow\ndescription: d\ndefaults:\n  timeout_seconds: { default: 5, prod: 60 }\n",
	})
	if _, err := Run(repoOf(t, files), "v"); err != nil {
		t.Errorf("no environment has it: %v", err)
	}
	files["rdk/prod.yaml"] = envYAML("prod", "prod", "prod")
	delete(files, demoDeploymentPath)
	_, err := Run(repoOf(t, files), "v")
	wantCodes(t, err, diag.CodeAPIFunctionTimeout)
	if !strings.Contains(err.Error(), "type prod") {
		t.Error(err)
	}
}

func TestADocumentOutsideTheRepository(t *testing.T) {
	_, err := Run(repoOf(t, apiFiles(map[string]string{"rdk/core.yaml": strings.Replace(apiYAML, "api/openapi.yaml", "../openapi.yaml", 1)})), "v")
	wantCodes(t, err, diag.CodeFieldBadFormat)
}

// What the tests get for a call that takes a login token, and what the API and the pool do.
func TestTestsWithALogin(t *testing.T) {
	m := repoOf(t, loginFiles(map[string]string{"rdk/people.yaml": testedPool, "rdk/smoke.yaml": loggedIn("people", "me"),
		"rdk/prod.yaml": "kind: environment\nname: prod\ndescription: d\ntype: prod\naccount: main\n", "rdk/dev.yaml": "kind: environment\nname: dev\ndescription: d\ntype: dev\naccount: main\n"}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	var main struct {
		Module map[string]map[string]any
	}
	if err := json.Unmarshal([]byte(fileText(t, m, "rdk-managed/terraform/main.tf.json")), &main); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(main.Module["smoke"]["values"]); got != `map[RDK_API_CORE_URL:${module.core.url} RDK_API_PEOPLE_TEST_LOGIN_TESTER:${module.people.test_logins["tester"]}]` {
		t.Errorf("the tests get %s", got)
	}
	// The only leave is for the secrets: a token is the leave for the call.
	statements, _ := main.Module["smoke"]["policy_statements"].([]any)
	if len(statements) != 1 || !strings.Contains(fmt.Sprint(statements), "cognito-idp:AddUserPoolClientSecret") || !strings.Contains(fmt.Sprint(statements), "${module.people.test_logins_arn}") {
		t.Errorf("the tests may do %v", statements)
	}
	if got := main.Module["people"]["allow_test_logins"]; got != `${var.settings["people"]["allow_test_logins"]}` {
		t.Errorf("whether the pool has test logins is %v", got)
	}
	for env, want := range map[string]string{"dev": `"allow_test_logins": true`, "prod": `"allow_test_logins": false`} {
		if text := fileText(t, m, "rdk-managed/terraform/environments/"+env+".tfvars.json"); !strings.Contains(text, want) {
			t.Errorf("%s: no %s in\n%s", env, want, text)
		}
	}
}

// What a function gets of a user pool that it connects to: values, and no leave to do anything.
func TestAFunctionWithTheDetailsOfAUserPool(t *testing.T) {
	m := repoOf(t, loginFiles(map[string]string{"rdk/me.yaml": behindAnAPI("me") + "connections: { people: [{ apps: [web] }] }\n"}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	var main struct {
		Module map[string]map[string]any
	}
	if err := json.Unmarshal([]byte(fileText(t, m, "rdk-managed/terraform/main.tf.json")), &main); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(main.Module["me"]["connection_values"]); got != `map[PEOPLE_ISSUER:${module.people.issuer} PEOPLE_LOGIN_URL:${module.people.login_url} PEOPLE_WEB_CLIENT_ID:${module.people.client_ids["web"]} PEOPLE_WEB_SCOPES:${module.people.client_scopes["web"]}]` {
		t.Errorf("the function gets %s", got)
	}
	for _, input := range []string{"policy_statements", "access_policies"} {
		if got, given := main.Module["me"][input]; given {
			t.Errorf("the function has %s: %v", input, got)
		}
	}
}

func TestMistakesWithAppsOfAUserPool(t *testing.T) {
	reader := func(settings string) map[string]string {
		return map[string]string{"rdk/people.yaml": testedPool, "rdk/reader.yaml": lambdaYAMLNamed("reader") + "connections: { people: " + settings + " }\n"}
	}
	for name, tt := range map[string]struct {
		files             map[string]string
		code, field, hint string
	}{
		"no such app":     {reader("[{ apps: [web, wbe] }]"), diag.CodeConnectionAppUnknown, "connections.people[0].apps[1]", "the apps of people are web"},
		"none":            {reader("[{ apps: [] }]"), diag.CodeEmptyField, "connections.people[0].apps", ""},
		"nothing said":    {reader("[{}]"), diag.CodeMissingField, "connections.people[0].apps", "web"},
		"one twice":       {reader("[{ apps: [web, web] }]"), diag.CodeListDuplicate, "connections.people[0].apps[1]", ""},
		"both":            {reader("[{ apps: [web], test_login: tester }]"), diag.CodeConnectionCapabilityMissing, "connections.people[0].test_login", "apps: [web]"},
		"apps for tests":  {map[string]string{"rdk/people.yaml": testedPool, "rdk/smoke.yaml": strings.Replace(loggedIn("people", "me"), "test_login: tester", "apps: [web]", 1)}, diag.CodeConnectionAppsRefused, "connections.people[0].apps", "test_login: tester"},
		"a name for two":  {map[string]string{"rdk/people.yaml": strings.Replace(poolYAML, "  web:", "  web_app:", 1)}, diag.CodeFieldNotIdentifier, "clients.web_app", "dashes"}, // so no two apps give one variable
		"its own of that": {map[string]string{"rdk/reader.yaml": lambdaYAMLNamed("reader") + "variables: { PEOPLE_ISSUER: x }\nconnections: { people: [{ apps: [web] }] }\n"}, diag.CodeConnectionKeyCollision, "variables.PEOPLE_ISSUER", ""},
	} {
		_, err := Run(repoOf(t, loginFiles(tt.files)), "v")
		all := everyMistake(err)
		if len(all) != 1 || all[0].Code != tt.code || all[0].Field != tt.field || !strings.Contains(all[0].Hint, tt.hint) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The values count towards Lambda's limit on a function's variables, with the project's name in
// each scope.
func TestTheDetailsOfAUserPoolCountTowardsTheLimit(t *testing.T) {
	long := strings.Repeat("s", 190)
	files := func(scopes int) map[string]string {
		text := "scopes: { api: Read your notes, spare: Not used"
		for i := range scopes {
			text += fmt.Sprintf(", %s%02d: d", long, i)
		}
		pool := strings.Replace(strings.Replace(poolYAML, "scopes: { api: Read your notes, spare: Not used", text, 1), ", scopes: [api]", "", 1)
		return loginFiles(map[string]string{"rdk/people.yaml": pool, "rdk/me.yaml": behindAnAPI("me") + "connections: { people: [{ apps: [web] }] }\n"})
	}
	if _, err := Run(repoOf(t, files(15)), "v"); err != nil {
		t.Errorf("what fits is refused: %v", err)
	}
	_, err := Run(repoOf(t, files(21)), "v")
	wantCodes(t, err, diag.CodeEnvironmentTooLarge)
	if !strings.Contains(err.Error(), "will exceed") || !strings.Contains(err.Error(), "people: ") {
		t.Error(err)
	}
}

// pathText is apiText with a call for one thread, and one that takes the rest of its path.
const pathText = apiText + `  /threads/{thread}/files/{rest+}:
    get: { operationId: files }
  /others/{other}:
    get: { operationId: other, x-rdk-function: spare, parameters: [{ name: other, in: path, required: true, schema: { type: string } }], responses: { "200": { description: d } } }
`

// Any caller can type any path, so a limit takes a value from it only where roles sign the calls.
func TestALimitByThePath(t *testing.T) {
	files := func(more map[string]string) map[string]string {
		out := apiFiles(map[string]string{"rdk/photos.yaml": photosYAML, "rdk/spare.yaml": behindAnAPI("spare"), "api/openapi.yaml": pathText,
			"rdk/mail.yaml": limitedMail("path.thread")})
		for name, text := range more {
			out[name] = text
		}
		return out
	}
	m := repoOf(t, files(nil))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if code, err := m.ReadFile("rdk-managed/lambda/mail/limits/limits.go"); err != nil || !strings.Contains(string(code), `PathVariable("user", "thread")`) {
		t.Errorf("%v:\n%s", err, code)
	}

	me := strings.Replace(limitedMail("path.thread"), "name: mail", "name: me", 1)
	const from = "limits.own.values.user.from"
	for name, tt := range map[string]struct {
		files      map[string]string
		file, says string
	}{
		"a login token":       {loginFiles(map[string]string{"rdk/photos.yaml": photosYAML, "rdk/me.yaml": me}), "me.yaml", "a person can type any path"},
		"nearly a variable":   {files(map[string]string{"rdk/mail.yaml": limitedMail("path.thred")}), "mail.yaml", `"path.thread"`},
		"another variable":    {files(map[string]string{"rdk/mail.yaml": limitedMail("path.zebra")}), "mail.yaml", "are thread:"},
		"of another function": {files(map[string]string{"rdk/mail.yaml": limitedMail("path.other")}), "mail.yaml", "no call of the function"},
		"the rest of a path":  {files(map[string]string{"rdk/mail.yaml": limitedMail("path.rest")}), "mail.yaml", "{rest+}"},
		"no variables at all": {files(map[string]string{"api/openapi.yaml": apiText + "  /s:\n    get: { operationId: s, x-rdk-function: spare, responses: { \"200\": { description: d } } }\n"}), "mail.yaml", "such as {thread}"},
		"nothing calls it":    {files(map[string]string{"rdk/solo.yaml": strings.Replace(limitedMail("path.thread"), "name: mail\ndescription: d\n", "name: solo\ndescription: d\ninput: { aws: APIGatewayV2HTTPRequest }\noutput: { aws: APIGatewayV2HTTPResponse }\n", 1)}), "solo.yaml", "no http-api"},
	} {
		_, err := Run(repoOf(t, tt.files), "v")
		all := everyMistake(err)
		if len(all) != 1 {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if d := all[0]; d.Code != diag.CodeLimitInputMismatch || d.File != tt.file && !strings.HasSuffix(d.File, "/"+tt.file) || d.Field != from || !strings.Contains(d.Summary+d.Hint, tt.says) {
			t.Errorf("%s: %+v", name, d)
		}
	}
}

// openText is apiText with two calls for anyone, from line 10, for the function pub. The first has the
// limits that the API's settings say.
var openText = strings.Replace(apiText, "x-rdk-auth: iam }", `x-rdk-auth: iam }, anyone: { type: http, scheme: none, x-rdk-auth: open, description: Needed before a login },
  many: { type: http, scheme: none, x-rdk-auth: open, x-rdk-requests-per-second: 7, x-rdk-burst: 9, description: Asked for all the time }`, 1) +
	`  /clients/{name}:
    get: { operationId: getClient, x-rdk-function: pub, security: [{ anyone: [] }], parameters: [{ name: name, in: path, required: true, schema: { type: string } }], responses: { "200": { description: d } } }
  /status:
    get: { operationId: getStatus, x-rdk-function: pub, security: [{ many: [] }], responses: { "200": { description: d } } }
`

// openFiles is an API with open calls beside calls for roles, with changes.
func openFiles(more map[string]string) map[string]string {
	files := apiFiles(map[string]string{"rdk/pub.yaml": behindAnAPI("pub"), "api/openapi.yaml": openText})
	for name, text := range more {
		files[name] = text
	}
	return files
}

// Only the document opens a call, and everything that rdk makes says so.
func TestAnAPIWithOpenCalls(t *testing.T) {
	m := repoOf(t, openFiles(map[string]string{
		"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/prod.yaml": envYAML("prod", "prod", "prod"),
		"rdk/floods.yaml": "kind: policy/http-api\nname: floods\ndescription: d\ndefaults:\n  open_requests_per_second: { default: 2, prod: 40 }\n",
	}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	in := moduleInputs(t, m.ReadFile, "core")
	if got := fmt.Sprint(in["routes"]); !strings.Contains(got, "GET /clients/{name}:map[authorization:NONE function:pub]") || strings.Count(got, "NONE") != 2 || strings.Count(got, "AWS_IAM") != 2 {
		t.Error(got)
	}
	if got := fmt.Sprint(in["open_routes"]); got != "map[GET /clients/{name}:map[] GET /status:map[burst:9 requests_per_second:7]]" {
		t.Error(got)
	}
	for env, want := range map[string]string{"dev": `"open_requests_per_second": 2`, "prod": `"open_requests_per_second": 40`} {
		if text := fileText(t, m, "rdk-managed/terraform/environments/"+env+".tfvars.json"); !strings.Contains(text, want) {
			t.Errorf("%s: no %s in\n%s", env, want, text)
		}
	}
	readme := fileText(t, m, "rdk-managed/README.md")
	for _, want := range []string{"open to anyone", "Needed before a login", "Asked for all the time", "at most 7 a second"} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README does not say %q", want)
		}
	}
	if text := fileText(t, m, "rdk-managed/openapi/core.json"); strings.Count(text, `"security":[]`)+strings.Count(text, `"security": []`) != 2 || strings.Contains(text, "anyone") {
		t.Errorf("the published document:\n%s", text)
	}
}

func TestMistakesWithOpenCalls(t *testing.T) {
	doc := func(old, new string) map[string]string {
		return map[string]string{"api/openapi.yaml": strings.Replace(openText, old, new, 1)}
	}
	reader := func(entry string) map[string]string {
		return map[string]string{"rdk/reader.yaml": lambdaYAMLNamed("reader") + "connections:\n  core:\n    - " + entry + "\n"}
	}
	limited := func(from string) map[string]string {
		return map[string]string{"rdk/photos.yaml": photosYAML, "rdk/pub.yaml": strings.Replace(limitedMail(from), "name: mail", "name: pub", 1)}
	}
	for name, tt := range map[string]struct {
		files       map[string]string
		code, file  string
		field, hint string
	}{
		"no reason":         {doc(", description: Needed before a login", ""), diag.CodeAPICallOpen, "api/openapi.yaml", "", "description"},
		"for every call":    {doc("security: [{ aws: [] }]", "security: [{ anyone: [] }]"), diag.CodeAPICallOpen, "api/openapi.yaml", "", ""},
		"a scope":           {doc("{ anyone: [] }", "{ anyone: [api] }"), diag.CodeAPICallOpen, "api/openapi.yaml", "", ""},
		"a limit elsewhere": {doc("x-rdk-auth: iam }", "x-rdk-auth: iam, x-rdk-burst: 5 }"), diag.CodeAPIExtension, "api/openapi.yaml", "", ""},
		"too many":          {doc("second: 7", "second: 10001"), diag.CodeAPIExtension, "api/openapi.yaml", "", ""},
		"both callers":      {doc("getStatus, x-rdk-function: pub, security: [{ many: [] }]", "getStatus, x-rdk-function: pub"), diag.CodeFunctionCallersMixed, "api/openapi.yaml", "", ""},
		"a path's limit":    {limited("path.name"), diag.CodeLimitsNotAccepted, "pub.yaml", "limits", "remove limits"},
		"a role's limit":    {limited("caller.role"), diag.CodeLimitsNotAccepted, "pub.yaml", "limits", "remove limits"},
		"a login's limit":   {limited("token.sub"), diag.CodeLimitsNotAccepted, "pub.yaml", "limits", "remove limits"},
		"a connection":      {reader("calls: [getStatus]"), diag.CodeConnectionCallOpen, "reader.yaml", "connections.core[0].calls[0]", "address"},
		"a test's where":    {map[string]string{"rdk/smoke.yaml": "kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { core: [{ calls: [getClient], where: { name: a } }] }\n"}, diag.CodeConnectionWhereVariable, "smoke.yaml", "connections.core[0].where.name", ""},
	} {
		_, err := Run(repoOf(t, openFiles(tt.files)), "v")
		all := everyMistake(err)
		if len(all) != 1 {
			t.Errorf("%s: %v", name, err)
			continue
		}
		d := all[0]
		if d.Code != tt.code || !strings.HasSuffix(d.File, tt.file) || tt.field != "" && d.Field != tt.field || d.Hint == "" || !strings.Contains(d.Hint, tt.hint) {
			t.Errorf("%s: %+v", name, d)
		}
	}
	_, err := Run(repoOf(t, openFiles(limited("input.id"))), "v")
	if all := everyMistake(err); len(all) == 0 {
		t.Error("a limit from what anyone sends is accepted")
	}
}

// Tests may call an open call of this project's API, and need no leave for it.
func TestTestsOfAnOpenCall(t *testing.T) {
	m := repoOf(t, openFiles(map[string]string{"rdk/smoke.yaml": smoke("getClient, getStatus")}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	in := moduleInputs(t, m.ReadFile, "smoke")
	if got, ok := in["policy_statements"].([]any); !ok || len(got) != 0 { // the module takes no null
		t.Errorf("the tests may do %v", in["policy_statements"])
	}
	if got := fmt.Sprint(in["values"]); got != "map[RDK_API_CORE_URL:${module.core.url}]" {
		t.Error(got)
	}
}
