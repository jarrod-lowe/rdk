package openapi

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// publishedAgain is the published document as rdk's own reader has it.
func publishedAgain(t *testing.T, d *Document) *Document {
	t.Helper()
	again, err := ParsePublished(d.Published, "published.json")
	if err != nil {
		t.Fatalf("the published document cannot be read: %v\n%s", err, d.Published)
	}
	return again
}

// Everything that a reader sees, for a document that has x- keys wherever one can be: as an
// extension it goes, and as data or a name of the author's it stays.
func TestThePublishedDocument(t *testing.T) {
	d := mustParse(t, `openapi: 3.1.0
info: {title: "Mail <b>", version: "1", x-team: us}
x-rdk-function: mail
x-Owner: us
x-more: {deep: {a: 1}}
security: [{aws: []}]
paths:
  x-note: hidden
  /types/{type}/messages:
    x-rdk-function: other
    parameters: [{name: type, in: path, required: true, x-a: 1, schema: {type: string, x-b: 2}}]
    get:
      operationId: getType
      description: What a person reads
      x-rdk-function: mail
      parameters:
        - {name: x-trace, in: header, schema: {type: string}, example: {x-c: stays}}
      responses:
        x-d: hidden
        "200":
          description: d
          headers: {x-count: {schema: {type: integer}, x-e: hidden}}
          links: {x-next: {operationId: getType, parameters: {x-page: text}, requestBody: {x-f: stays}, x-g: hidden}}
          content:
            application/json:
              schema: {$ref: "#/components/schemas/x-Body"}
              examples: {x-one: {summary: s, value: {x-h: stays}, x-i: hidden}}
  /me:
    get: {operationId: getMe, x-rdk-function: people, security: [{x-login: [api]}], responses: {"200": {description: d}}}
components:
  x-j: hidden
  schemas:
    x-Body:
      type: object
      x-k: hidden
      required: [x-foo]
      properties:
        x-foo: {type: string, x-l: hidden, default: x-m, enum: [x-m]}
        any: {default: {x-n: stays}, examples: [{x-o: stays}]}
    Unused: {dependentRequired: {x-foo: [any]}, X-p: hidden}
  securitySchemes:
    aws: {type: apiKey, name: Authorization, in: header, description: Sign it, x-rdk-auth: iam, x-q: hidden}
    x-login: {type: oauth2, flows: {implicit: {authorizationUrl: "https://hidden.example.com", scopes: {}}}, x-rdk-auth: token, x-rdk-user-pool: people}
    spare: {type: http, scheme: basic, x-r: hidden}
`)
	want := `{
  "components": {
    "schemas": {
      "Unused": {
        "dependentRequired": {
          "x-foo": [
            "any"
          ]
        }
      },
      "x-Body": {
        "properties": {
          "any": {
            "default": {
              "x-n": "stays"
            },
            "examples": [
              {
                "x-o": "stays"
              }
            ]
          },
          "x-foo": {
            "default": "x-m",
            "enum": [
              "x-m"
            ],
            "type": "string"
          }
        },
        "required": [
          "x-foo"
        ],
        "type": "object"
      }
    },
    "securitySchemes": {
      "aws": {
        "description": "Sign it",
        "scheme": "aws4-hmac-sha256",
        "type": "http"
      },
      "spare": {
        "scheme": "basic",
        "type": "http"
      },
      "x-login": {
        "scheme": "bearer",
        "type": "http"
      }
    }
  },
  "info": {
    "title": "Mail <b>",
    "version": "1"
  },
  "openapi": "3.1.0",
  "paths": {
    "/me": {
      "get": {
        "operationId": "getMe",
        "responses": {
          "200": {
            "description": "d"
          }
        },
        "security": [
          {
            "x-login": [
              "api"
            ]
          }
        ]
      }
    },
    "/types/{type}/messages": {
      "get": {
        "description": "What a person reads",
        "operationId": "getType",
        "parameters": [
          {
            "example": {
              "x-c": "stays"
            },
            "in": "header",
            "name": "x-trace",
            "schema": {
              "type": "string"
            }
          }
        ],
        "responses": {
          "200": {
            "content": {
              "application/json": {
                "examples": {
                  "x-one": {
                    "summary": "s",
                    "value": {
                      "x-h": "stays"
                    }
                  }
                },
                "schema": {
                  "$ref": "#/components/schemas/x-Body"
                }
              }
            },
            "description": "d",
            "headers": {
              "x-count": {
                "schema": {
                  "type": "integer"
                }
              }
            },
            "links": {
              "x-next": {
                "operationId": "getType",
                "parameters": {
                  "x-page": "text"
                },
                "requestBody": {
                  "x-f": "stays"
                }
              }
            }
          }
        }
      },
      "parameters": [
        {
          "in": "path",
          "name": "type",
          "required": true,
          "schema": {
            "type": "string"
          }
        }
      ]
    }
  },
  "security": [
    {
      "aws": []
    }
  ]
}
`
	if diff := cmp.Diff(want, string(d.Published)); diff != "" {
		t.Error(diff)
	}
	if d.PublishedBy != "mail" {
		t.Errorf("%q answers with it, and not the function of the first call in the file", d.PublishedBy)
	}
	calls := map[string]Auth{}
	for _, c := range publishedAgain(t, d).Calls {
		calls[c.OperationID] = Auth{Check: c.Auth.Check, Scope: c.Auth.Scope}
	}
	if diff := cmp.Diff(map[string]Auth{"getType": {Check: AuthIAM}, "getMe": {Check: AuthToken, Scope: "api"}}, calls); diff != "" {
		t.Error(diff)
	}
}

// A call with any method is there once for each that has no call of its own.
func TestACallWithAnyMethodIsPublishedForEach(t *testing.T) {
	d := mustParse(t, document("3.1.0", secure, `  /a:
    get: `+op("getA")+`
    x-amazon-apigateway-any-method: `+op("other", "description: Any", "requestBody: {content: {text/plain: {}}}")+`
  /files/{rest+}:
    x-amazon-apigateway-any-method: `+op("rest-of-it", "x-rdk-function: people", "security: [{login: [api]}]"), ""))
	var got []string
	for _, c := range publishedAgain(t, d).Calls {
		got = append(got, c.RouteKey()+" "+c.OperationID+" "+string(c.Auth.Check)+c.Auth.Scope)
		if strings.HasPrefix(c.OperationID, "other") && (c.Description != "Any" || (c.Body == nil) != (c.Method == "HEAD")) {
			t.Errorf("%s: %+v", c.RouteKey(), c)
		}
	}
	want := []string{
		"DELETE /a otherDelete iam", "GET /a getA iam", "HEAD /a otherHead iam", "OPTIONS /a otherOptions iam", "PATCH /a otherPatch iam", "POST /a otherPost iam", "PUT /a otherPut iam",
		"DELETE /files/{rest+} rest-of-itDelete tokenapi", "GET /files/{rest+} rest-of-itGet tokenapi", "HEAD /files/{rest+} rest-of-itHead tokenapi", "OPTIONS /files/{rest+} rest-of-itOptions tokenapi",
		"PATCH /files/{rest+} rest-of-itPatch tokenapi", "POST /files/{rest+} rest-of-itPost tokenapi", "PUT /files/{rest+} rest-of-itPut tokenapi",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Error(diff)
	}
}

// A path item that a path refers to is written out where it is.
// OpenAPI 3.0 allows a scope only for OAuth and OpenID Connect, and 3.1 for every scheme.
func TestTheScopeOfALoginToken(t *testing.T) {
	const paths = `  /a: {get: {operationId: a, description: Reads it., responses: {"200": {description: d}}}, put: {operationId: b, security: [{login: [admin]}], responses: {"200": {description: d}}}}
  /b:
    x-amazon-apigateway-any-method: {operationId: c, security: [{aws: []}], x-rdk-function: jobs, responses: {"200": {description: d}}}`
	for version, want := range map[string][]string{
		"3.0.3": {"Reads it.\n\nThe login token needs the scope api. []", "The login token needs the scope admin. []", "[]"},
		"3.1.0": {"Reads it. [api]", " [admin]", "[api]"},
	} {
		d := mustParse(t, document(version, "security: [{login: [api]}]\nx-rdk-function: mail", paths, ""))
		type operation struct {
			Description string
			Security    []map[string][]string
		}
		var got struct {
			Security []map[string][]string
			Paths    map[string]map[string]operation
		}
		if err := json.Unmarshal(d.Published, &got); err != nil {
			t.Fatal(err)
		}
		a, b, c := got.Paths["/a"]["get"], got.Paths["/a"]["put"], got.Paths["/b"]["post"]
		scopes := a.Security // get has none of its own
		if scopes == nil {
			scopes = got.Security
		}
		have := []string{fmt.Sprint(a.Description, " ", scopes[0]["login"]), fmt.Sprint(b.Description, " ", b.Security[0]["login"]), fmt.Sprint(got.Security[0]["login"])}
		if diff := cmp.Diff(want, have); diff != "" {
			t.Errorf("%s (-want +got):\n%s", version, diff)
		}
		if c.Description != "" || len(c.Security[0]["aws"]) != 0 {
			t.Errorf("%s: a call for roles is %+v", version, c)
		}
	}
}

func TestASharedPathItemIsPublished(t *testing.T) {
	d := mustParse(t, document("3.1.0", secure, "  /a: {$ref: '#/components/pathItems/A'}", "  pathItems: {A: {x-rdk-function: a, x-amazon-apigateway-any-method: "+op("a")+"}}"))
	if got := publishedAgain(t, d).Calls; len(got) != 7 || got[0].Path != "/a" || d.PublishedBy != "a" {
		t.Errorf("%+v", got)
	}
}

func TestWhatCannotBePublished(t *testing.T) {
	any := func(id string) string { return "{x-amazon-apigateway-any-method: " + op(id) + "}" }
	large := strings.Repeat("a", maxBytes/8)
	for name, c := range map[string]struct {
		doc  string
		rule Rule
		line int
		want string
	}{
		"an id of another call":   {document("3.1.0", secure, "  /a: "+any("other")+"\n  /b: {get: "+op("otherGet")+"}", ""), RuleName, 7, `"otherGet" would be the same name as one that comes from line 8`},
		"the same name in Go":     {document("3.1.0", secure, "  /a: "+any("other")+"\n  /b: {get: "+op("other_get")+"}", ""), RuleName, 7, `"otherGet" would be the same`},
		"the same but for case":   {document("3.1.0", secure, "  /a: "+any("other")+"\n  /b: {get: "+op("OTHERPUT")+"}", ""), RuleName, 7, `"otherPut" would be the same`},
		"its own path's document": {document("3.1.0", secure, "  /openapi.json: {get: "+op("a")+"}", ""), RuleReserved, 7, "answers GET /openapi.json itself"},
		"any method on that path": {document("3.1.0", secure, "  /openapi.json: "+any("a"), ""), RuleReserved, 7, "answers GET /openapi.json itself"},
		"that path, for a login":  {document("3.1.0", secure, "  /openapi.json: {get: "+op("a", "security: [{login: [api]}]")+"}", ""), RuleReserved, 7, "answers GET /openapi.json itself"},
		"that path, by a $ref":    {document("3.1.0", secure, "  /openapi.json: {$ref: '#/components/pathItems/A'}", "  pathItems: {A: {get: "+op("a")+"}}"), RuleReserved, 9, "answers GET /openapi.json itself"},
		"a $ref to an extension":  {document("3.1.0", secure, "  /a: {get: "+op("a", "parameters: [{$ref: '#/components/x-p/P'}]")+"}", "  x-p: {P: {name: p, in: query, schema: {type: string}}}"), RuleReference, 7, "has no x- keys, and without them"},
		"a $ref to any method":    {document("3.1.0", secure, "  /a: "+any("a")+"\n  /b: {get: "+op("b", "responses: {'200': {$ref: '#/paths/~1a/x-amazon-apigateway-any-method/responses/204'}}")+"}", ""), RuleReference, 8, "has no x- keys, and without them"},
		"a link to any method":    {document("3.1.0", secure, "  /a: "+any("other")+"\n  /b: {get: "+op("b", "responses: {'200': {description: d, links: {next: {operationId: other}}}}")+"}", ""), RuleReference, 8, `the link is to "other"`},
		"a link to it by path":    {document("3.1.0", secure, "  /a: "+any("other")+"\n  /b: {get: "+op("b", "responses: {'200': {description: d, links: {next: {operationRef: '#/paths/~1a/x-amazon-apigateway-any-method'}}}}")+"}", ""), RuleReference, 8, "a call with any method"},
		"a shared link to it":     {document("3.1.0", secure, "  /a: "+any("other"), "  links: {next: {operationId: other}}"), RuleReference, 9, `the link is to "other"`},
		"too much of it":          {document("3.1.0", secure, "  /a: {x-amazon-apigateway-any-method: "+op("a", "description: "+large)+", parameters: [{name: b, in: query, schema: {type: string}, description: "+large+large+"}]}", ""), RuleUnsupported, 1, "larger than 2 MiB"},
	} {
		got := problems(t, c.doc, "api.yaml")
		if !slices.ContainsFunc(got, func(p Problem) bool {
			return p.Rule == c.rule && p.Line == c.line && strings.Contains(p.Summary, c.want) && p.Hint != ""
		}) {
			t.Errorf("%s: want %s on line %d with %q:\n%v", name, c.rule, c.line, c.want, got)
		}
	}
	for name, doc := range map[string]string{
		"another method on that path": document("3.1.0", secure, "  /openapi.json: {post: "+op("a")+"}", ""),
		"a call that takes the rest":  document("3.1.0", secure, "  /{rest+}: "+any("a"), ""),
		"a variable there":            document("3.1.0", secure, "  /{name}: {get: "+op("a", "parameters: ["+parameter("name", "path", "{type: string}", "required: true")+"]")+"}", ""),
		"a link to one method":        document("3.1.0", secure, "  /a: {x-amazon-apigateway-any-method: "+op("other")+", get: "+op("one")+"}\n  /b: {get: "+op("b", "responses: {'200': {description: d, links: {next: {operationId: one}}}}")+"}", ""),
		// Its own GET is there, so the other has no otherGet.
		"a method that is not made": document("3.1.0", secure, "  /a: {x-amazon-apigateway-any-method: "+op("other")+", get: "+op("otherGet")+"}", ""),
	} {
		if got := problems(t, doc, "api.yaml"); len(got) > 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// What a document of somebody else's says of a caller, and nothing that rdk would have to guess.
func TestTheCallersOfAPublishedDocument(t *testing.T) {
	d, err := ParsePublished([]byte(`openapi: 3.1.0
info: {title: t, version: "1"}
security: [{signed: []}]
paths:
  /openapi.json: {get: {operationId: own, security: [], responses: {"200": {description: d}}}}
  /top: {get: {operationId: top, x-rdk-oops: 1, responses: {"200": {description: d}}}}
  /login: {get: {operationId: login, security: [{login: [api]}], responses: {"200": {description: d}}}}
  /scopes: {get: {operationId: scopes, security: [{login: [a, b]}], responses: {"200": {description: d}}}}
  /key: {get: {operationId: key, security: [{key: []}], responses: {"200": {description: d}}}}
  /either: {get: {operationId: either, security: [{signed: []}, {}], responses: {"200": {description: d}}}}
  /both: {get: {operationId: both, security: [{signed: [], key: []}], responses: {"200": {description: d}}}}
  /none: {get: {operationId: none, security: [{gone: []}], responses: {"200": {description: d}}}}
  /empty: {get: {operationId: empty, security: [{}], responses: {"200": {description: d}}}}
components:
  securitySchemes:
    signed: {type: http, scheme: AWS4-HMAC-SHA256}
    login: {type: http, scheme: bearer}
    key: {type: apiKey, in: header, name: k}
`), "other.yaml")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range d.Calls {
		got[c.OperationID] = string(c.Auth.Check) + " " + c.Auth.Scope + string(c.Auth.Unknown)
	}
	if diff := cmp.Diff(map[string]string{"own": " open", "top": "iam ", "login": "token api", "scopes": "token ", "key": " scheme", "either": " several", "both": " several", "none": " scheme", "empty": " open"}, got); diff != "" {
		t.Error(diff)
	}
	if d.Published != nil {
		t.Error("it is published again")
	}
}

// checkRoundTrip reads a published document again: it has the same calls, asks the same of who
// makes them, and is published as the same bytes.
func checkRoundTrip(t *testing.T, d *Document) {
	t.Helper()
	line := func(c Call, method, id string) string {
		// An open call is one that asks for nothing, once the scheme that opens it is left out.
		out := method + " " + c.Path + " " + id + " " + string(c.Auth.Check) + string(c.Auth.Unknown) + " " + c.Auth.Scope
		for _, p := range c.Parameters {
			out += " " + string(p.In) + ":" + p.Name
		}
		for _, r := range c.Replies {
			out += " " + r.Status
		}
		return out
	}
	var want, got []string
	for _, c := range d.Calls {
		if c.Method != AnyMethod {
			want = append(want, line(c, c.Method, c.OperationID))
			continue
		}
		for _, m := range Methods {
			if !slices.ContainsFunc(d.Calls, func(o Call) bool { return o.Path == c.Path && o.Method == m }) {
				want = append(want, line(c, m, methodID(c.OperationID, m)))
			}
		}
	}
	for _, c := range publishedAgain(t, d).Calls {
		got = append(got, line(c, c.Method, c.OperationID))
	}
	slices.Sort(want)
	slices.Sort(got)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("(-document +published):\n%s", diff)
	}
	root, err := readNodes(d.Published, "p.json")
	if err != nil {
		t.Fatal(err)
	}
	if again := newReader("p.json", root, true).publish(); string(again) != string(d.Published) {
		t.Errorf("published again it differs:\n%s", cmp.Diff(string(d.Published), string(again)))
	}
	if !json.Valid(d.Published) || d.Published[len(d.Published)-1] != '\n' {
		t.Error("it is not JSON with a line break at the end")
	}
}

// Every document in this repository but one, which is for the linter and has parts that rdk refuses.
func TestEveryDocumentIsReadAgain(t *testing.T) {
	is := regexp.MustCompile(`(?m)^openapi: "?3\.`)
	n := 0
	err := filepath.WalkDir("../..", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || filepath.Ext(p) != ".yaml" || filepath.ToSlash(p) == "../../internal/pipeline/testdata/openapi.yaml" {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil || !is.Match(raw) {
			return err
		}
		read := func() (*Document, error) { return Parse(raw, p) }
		// A golden project's document can use the schemas of its project.
		if in, ok := strings.CutPrefix(filepath.ToSlash(p), "../../testdata/golden/"); ok {
			project, inside, _ := strings.Cut(in, "/")
			files, err := schemaFilesOf(filepath.Join("../../testdata/golden", project))
			if err != nil {
				return err
			}
			read = func() (*Document, error) { return ParseWith(raw, inside, files) }
		}
		d, err := read()
		if err != nil {
			return err
		}
		n++
		t.Run(filepath.ToSlash(p), func(t *testing.T) {
			checkRoundTrip(t, d)
			for range 5 {
				if again, err := read(); err != nil || string(again.Published) != string(d.Published) {
					t.Fatalf("another time it differs: %v", err)
				}
			}
		})
		return nil
	})
	if err != nil || n < 6 {
		t.Errorf("%d documents, %v", n, err)
	}
}

func schemaFilesOf(project string) ([]SchemaFile, error) {
	paths, err := filepath.Glob(filepath.Join(project, "schemas", "*"))
	if err != nil {
		return nil, err
	}
	files := make([]SchemaFile, 0, len(paths))
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		files = append(files, SchemaFile{Path: "schemas/" + filepath.Base(p), Raw: raw})
	}
	return files, nil
}

// The copy of another API's document: one form for one content, and the document is read from it.
func TestTheCopyOfADocument(t *testing.T) {
	const yaml = "openapi: 3.1.0\ninfo: {title: t, version: '1', x-a: 1}\npaths:\n  /b: {get: {operationId: b, security: [{s: []}], responses: {'200': {description: d}}}}\n  /a: {get: {operationId: a, responses: {'200': {description: d}}}}\ncomponents: {securitySchemes: {s: {scheme: aws4-hmac-sha256, type: http}}}\n"
	const json = `{"paths":{"/a":{"get":{"responses":{"200":{"description":"d"}},"operationId":"a"}},"/b":{"get":{"operationId":"b","security":[{"s":[]}],"responses":{"200":{"description":"d"}}}}},
		"components":{"securitySchemes":{"s":{"type":"http","scheme":"aws4-hmac-sha256"}}},"info":{"version":"1","title":"t"},"openapi":"3.1.0"}`
	a, err := Canonical([]byte(yaml), "core")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Canonical([]byte(json), "core")
	if err != nil {
		t.Fatal(err)
	}
	again, err := Canonical(a.Published, "core")
	if err != nil || string(a.Published) != string(b.Published) || string(a.Published) != string(again.Published) || strings.Contains(string(a.Published), "x-a") {
		t.Errorf("%v\n%s\n%s\n%s", err, a.Published, b.Published, again.Published)
	}
	if len(a.Calls) != 2 || a.Calls[1].Auth.Check != AuthIAM || a.File != "core" {
		t.Errorf("%+v", a)
	}
	// What an API of rdk's publishes is in this form already.
	d := mustParse(t, document("3.1.0", secure, "  /a: {x-amazon-apigateway-any-method: "+op("a")+"}", ""))
	if own, err := Canonical(d.Published, "core"); err != nil || string(own.Published) != string(d.Published) {
		t.Errorf("%v\n%s", err, cmp.Diff(string(d.Published), string(own.Published)))
	}
	// The project's own file gives the same, for whoever names that one.
	if own, err := Canonical([]byte(document("3.1.0", secure, "  /a: {x-amazon-apigateway-any-method: "+op("a")+"}", "")), "core"); err != nil || string(own.Published) != string(d.Published) {
		t.Errorf("%v", err)
	}
	for _, bad := range []string{"", "<html></html>", "a: 1", "openapi: 3.1.0", `{"message":"Not Found"}`} {
		if d, err := Canonical([]byte(bad), "core"); err == nil {
			t.Errorf("%q: %+v", bad, d)
		}
	}
	if b, err := JSON([]byte("a: [1, x]"), "core"); err != nil || string(b) != `{"a":[1,"x"]}` {
		t.Errorf("%s, %v", b, err)
	}
}
