package apigen

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/openapi"
)

// withFiles is the code for a document that uses schemas with files of their own, and for those, by path in its project.
func withFiles(t *testing.T, document, function string, schemas map[string]string) (map[string]string, error) {
	t.Helper()
	var in []openapi.SchemaFile
	for name, text := range schemas {
		in = append(in, openapi.SchemaFile{Path: "schemas/" + name, Raw: []byte(text)})
	}
	shared, err := openapi.ReadSchemas(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := openapi.ParseWith([]byte(document), "api/openapi.yaml", in)
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Runtime: options.Runtime, API: "example.com/m/rdk-managed/api/" + function, Schemas: "example.com/m/rdk-managed/schemas", Handler: function}
	out := map[string]string{}
	for dir, f := range map[string]func() ([]File, error){
		"rdk-managed/httpapi/":              Runtime,
		"rdk-managed/schemas/":              func() ([]File, error) { return Schemas(shared, SharedPackage, "schemas") },
		"rdk-managed/api/" + function + "/": func() ([]File, error) { return Package(doc, function, o) },
		"handlers/" + function + "/":        func() ([]File, error) { return Seeds(doc, function, o) },
	} {
		files, err := f()
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			out[dir+file.Name] = string(file.Content)
		}
	}
	return out, nil
}

// The types of the schemas that have files serve an API as its own do: each schema of testdata/shapes/api.yaml is in a file
// here, and the same test sends the same values. That includes each default, which is filled in, and each null.
func TestWhatPassesTheCheckFitsTheTypesOfFiles(t *testing.T) {
	raw, err := os.ReadFile("testdata/shapes/api.yaml")
	if err != nil {
		t.Fatal(err)
	}
	test, err := os.ReadFile("testdata/shapes/user/shapes_test.go")
	if err != nil {
		t.Fatal(err)
	}
	head, rest, _ := strings.Cut(string(raw), "  schemas:\n")
	schemas, tail, _ := strings.Cut(rest, "  securitySchemes:")
	lead := regexp.MustCompile(`#/components/schemas/(\w+)`)
	to := func(text, before string) string {
		return lead.ReplaceAllStringFunc(text, func(s string) string {
			return before + strings.ToLower(s[strings.LastIndex(s, "/")+1:]) + ".yaml"
		})
	}
	files := map[string]string{}
	starts := regexp.MustCompile(`(?m)^    (\w+):`).FindAllStringSubmatchIndex(schemas, -1)
	for i, at := range starts {
		end := len(schemas)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		name, text := strings.ToLower(schemas[at[2]:at[3]]), schemas[at[1]:end]
		if one, ok := strings.CutPrefix(strings.TrimSpace(text), "{"); ok {
			text = "\n" + strings.ReplaceAll(strings.TrimSuffix(one, "}"), ", ", "\n")
			text = strings.ReplaceAll(text, "\n", "\n      ")
		}
		if !strings.Contains(text, "\n      description:") {
			text = "\n      description: One of the shapes" + text
		}
		files[name+".yaml"] = to(strings.ReplaceAll(text, "\n      ", "\n"), "")
	}
	if len(files) != 5 {
		t.Fatalf("there are %d files", len(files))
	}
	out, err := withFiles(t, to(head, "../schemas/")+"  securitySchemes:"+tail, "shapes", files)
	if err != nil {
		t.Fatal(err)
	}
	if types := out["rdk-managed/api/shapes/types.go"]; strings.Contains(types, "type Shape") || !strings.Contains(out["rdk-managed/api/shapes/calls.go"]+types, "schemas.Shape") {
		t.Errorf("the API has a type of its own:\n%s", types)
	}
	problem := out["handlers/shapes/problem.go"]
	out["handlers/shapes/problem_test.go"] = problem // beside Handler, which the test has
	delete(out, "handlers/shapes/problem.go")
	delete(out, "handlers/shapes/echo_call.go")
	out["handlers/shapes/shapes_test.go"] = string(test)
	dir := newModule(t, out)
	goRun(t, dir, "vet", "./...")
	goRun(t, dir, "test", "./...")
}

const addressFile = "description: Where something is delivered\ntype: object\nrequired: [country]\nproperties:\n  country: { type: string }\n  city: { type: string, default: Nelson }\n"

// What a document makes of a schema's type: another name for it, or a field of a type of its own.
func TestTheTypesOfFilesInADocument(t *testing.T) {
	files, err := withFiles(t, document(`S:
      type: object
      required: [to]
      properties:
        to: {$ref: ../schemas/address.yaml}
        from: {$ref: ../schemas/address.yaml}
        back: {anyOf: [{$ref: '#/components/schemas/Home'}, {type: 'null'}]}
        all: {type: array, items: {$ref: ../schemas/address.yaml}}
        by: {type: object, additionalProperties: {$ref: ../schemas/country.yaml}}
    Home: {$ref: ../schemas/address.yaml}`), "mail", map[string]string{"address.yaml": addressFile, "country.yaml": "description: d\ntype: string\nenum: [NZ, AU]\n"})
	if err != nil {
		t.Fatal(err)
	}
	types := regexp.MustCompile(` +`).ReplaceAllString(files["rdk-managed/api/mail/types.go"], " ")
	for _, want := range []string{"type Home = schemas.Address\n", "To schemas.Address `json:\"to\"`", "From *schemas.Address `json:\"from,omitzero\"`", "Back httpapi.Optional[Home] `json:\"back,omitzero\"`",
		"All []schemas.Address `json:\"all,omitzero\"`", "By map[string]schemas.Country `json:\"by,omitzero\"`", `"example.com/m/rdk-managed/schemas"`} {
		if !strings.Contains(types, want) {
			t.Errorf("there is no %s in:\n%s", want, types)
		}
	}
	if strings.Contains(types, "type Address") || strings.Contains(types, "type Country") {
		t.Errorf("there is a copy of a type:\n%s", types)
	}
	files["handlers/mail/handler.go"] = "package mail\n\ntype Handler struct{}\n"
	goRun(t, newModule(t, files), "vet", "./...")
}

// A schema of the API's own that has all the fields of a file's has the types of the parts of that file too. In OpenAPI 3.0 those
// parts are schemas of their own.
func TestAPartOfAFileInATypeOfTheDocument(t *testing.T) {
	thing := "description: d\ntype: object\nrequired: [n]\nproperties:\n  n: { $ref: '#/$defs/n' }\n  line: { $ref: '#/$defs/line' }\n  state: { $ref: '#/$defs/state' }\n  lines: { type: array, items: { $ref: '#/$defs/line' } }\n" +
		"$defs:\n  n: { type: integer }\n  state: { type: string, enum: [a, b] }\n  line: { type: object, properties: { q: { $ref: '#/$defs/n' } } }\n"
	const own = "S: { allOf: [{ $ref: ../schemas/thing.yaml }, { type: object, properties: { more: { type: string } } }] }"
	for version, schemas := range map[string]string{"3.1.0": own, "3.0.3": own, "3.0.3 with the file too": own + "\n    T: { type: object, properties: { thing: { $ref: ../schemas/thing.yaml } } }"} {
		t.Run(version, func(t *testing.T) {
			text := strings.Replace(document(schemas), "openapi: 3.1.0", "openapi: "+strings.Fields(version)[0], 1)
			if strings.Contains(version, "too") {
				text = strings.Replace(text, "{'204': {description: Done}}", "{'200': {description: Done, content: {application/json: {schema: {$ref: '#/components/schemas/T'}}}}}", 1)
			}
			files, err := withFiles(t, text, "mail", map[string]string{"thing.yaml": thing})
			if err != nil {
				t.Fatal(err)
			}
			if types := files["rdk-managed/api/mail/types.go"]; strings.Count(types, "schemas.Thing") != strings.Count(schemas, "T: {") {
				t.Errorf("a part has the type of the whole:\n%s", types)
			}
			files["handlers/mail/handler.go"] = "package mail\n\ntype Handler struct{}\n"
			files["handlers/mail/part_test.go"] = `package mail

import (
	"encoding/json"
	"testing"

	api "example.com/m/rdk-managed/api/mail"
)

func TestIt(t *testing.T) {
	const in = ` + "`" + `{"n":3,"line":{"q":4},"state":"a","lines":[{"q":5}],"more":"x"}` + "`" + `
	var s api.S
	if err := json.Unmarshal([]byte(in), &s); err != nil {
		t.Fatal(err)
	}
	if out, err := json.Marshal(s); err != nil || string(out) != in || s.N != 3 || *s.Line.Q != 4 {
		t.Errorf("%s: %v", out, err)
	}
}
`
			goRun(t, newModule(t, files), "test", "./...")
		})
	}
}

// A body that is a file's schema itself: the package with the calls then uses the types, and its own variable has another name.
func TestABodyThatIsAFile(t *testing.T) {
	one := strings.Replace(document("S: {type: string}"), "'#/components/schemas/S'", "../schemas/address.yaml", 1)
	files, err := withFiles(t, one, "mail", map[string]string{"address.yaml": addressFile})
	if err != nil {
		t.Fatal(err)
	}
	if calls := files["rdk-managed/api/mail/calls.go"]; !strings.Contains(calls, "schemas.Address") {
		t.Errorf("the body has another type:\n%s", calls)
	}
	if !strings.Contains(files["rdk-managed/api/mail/dispatch.go"], "var checks []byte") {
		t.Errorf("the variable has the name of a package:\n%s", files["rdk-managed/api/mail/dispatch.go"])
	}
	files["handlers/mail/handler.go"] = "package mail\n\ntype Handler struct{}\n"
	goRun(t, newModule(t, files), "vet", "./...")
}

// The one thing that a message can have and a request cannot, as rdk fills in no default for a message.
func TestAFileThatNoAPICanUse(t *testing.T) {
	_, err := withFiles(t, strings.Replace(document("S: {type: string}"), "'#/components/schemas/S'", "../schemas/order.yaml", 1), "mail",
		map[string]string{"order.yaml": "description: d\ntype: object\nproperties:\n  to: { $ref: limited.yaml }\n", "limited.yaml": "description: d\ntype: object\nmaxProperties: 1\nproperties:\n  a: { type: string, default: x }\n  b: { type: string }\n"})
	problems, ok := err.(openapi.Problems) //nolint:errorlint // it has to be exactly this
	if !ok || !slices.ContainsFunc(problems, func(p openapi.Problem) bool {
		return p.File == "schemas/limited.yaml" && p.Line == 5 && strings.Contains(p.Summary, "with maxProperties")
	}) {
		t.Errorf("got %v", err)
	}
}
