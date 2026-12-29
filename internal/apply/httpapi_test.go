package apply

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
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
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "reader")); !strings.Contains(got, "CORE_URL:${module.core.url}") {
		t.Error(got)
	}
}

func TestMistakesInAnAPI(t *testing.T) {
	for name, tt := range map[string]struct {
		files       map[string]string
		code, file  string
		line        int
		field, hint string
	}{
		"no document":     {map[string]string{"rdk/core.yaml": strings.Replace(apiYAML, "openapi.yaml", "other.yaml", 1)}, diag.CodeAPIDocumentUnreadable, "core.yaml", 0, "openapi", "create the file"},
		"an open call":    {map[string]string{"api/openapi.yaml": strings.Replace(apiText, "listThreads,", "listThreads, security: [],", 1)}, diag.CodeAPICallOpen, "api/openapi.yaml", 8, "", ""},
		"no function":     {map[string]string{"api/openapi.yaml": strings.Replace(apiText, "function: mail", "function: mial", 1)}, diag.CodeAPIFunctionUnknown, "api/openapi.yaml", 8, "", `"mail"`},
		"another kind":    {map[string]string{"rdk/mail.yaml": "kind: s3-bucket\nname: mail\ndescription: d\n"}, diag.CodeAPIFunctionUnknown, "api/openapi.yaml", 8, "", "kind: lambda"},
		"two APIs":        {map[string]string{"rdk/zoo.yaml": strings.Replace(apiYAML, "core", "zoo", 1)}, diag.CodeAPIFunctionShared, "api/openapi.yaml", 8, "", "a function each"},
		"its own input":   {map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "input: { type: In }\n"}, diag.CodeAPIFunctionTypes, "mail.yaml", 0, "input", "remove input"},
		"AWS's output":    {map[string]string{"rdk/mail.yaml": behindAnAPI("mail") + "output: { aws: APIGatewayV2HTTPResponse }\n"}, diag.CodeAPIFunctionTypes, "mail.yaml", 0, "output", "remove output"},
		"not in the API":  {map[string]string{"rdk/other.yaml": behindAnAPI("other") + "output: { type: Out }\n"}, diag.CodeMissingField, "other.yaml", 0, "input", "x-rdk-function: other"},
		"no Go type":      {map[string]string{"api/openapi.yaml": strings.Replace(apiText, "listThreads,", "listThreads, parameters: [{ name: a-b, in: query, schema: { type: string } }, { name: a_b, in: query, schema: { type: string } }],", 1)}, diag.CodeAPIName, "api/openapi.yaml", 8, "", "change one"},
		"a token's limit": {map[string]string{"rdk/photos.yaml": photosYAML, "rdk/mail.yaml": limitedMail("token.sub")}, diag.CodeLimitInputMismatch, "mail.yaml", 0, "limits.own.values.user.from", "caller.role"},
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
