package apply

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/openapi"
)

// sharedJobFiles has an API whose document uses a schema that a queue uses too, with changes.
func sharedJobFiles(change map[string]string) map[string]string {
	files := apiFiles(map[string]string{
		"api/openapi.yaml": apiText + `  /jobs:
    post:
      operationId: addJob
      requestBody: { required: true, content: { application/json: { schema: { $ref: ../schemas/job.yaml } } } }
      responses: { "200": { description: d, content: { application/json: { schema: { type: object, properties: { job: { $ref: ../schemas/job.yaml } } } } } } }
`,
		"schemas/job.yaml":  jobSchema("") + "  part: { $ref: part.yaml }\n",
		"schemas/part.yaml": "$schema: https://json-schema.org/draft/2020-12/schema\ndescription: A part\ntype: object\nproperties:\n  size: { type: integer, default: 1 }\n",
		"rdk/config.yaml":   "kind: config\nname: demo\n",
		"rdk/dev.yaml":      envYAML("dev", "dev", "workloads-dev"),
		"rdk/worker.yaml":   behindAnAPI("worker"),
		"rdk/jobs.yaml":     queueWith("jobs", "worker", "schemas: [job]"),
	})
	for name, text := range change {
		files[name] = text
	}
	return files
}

func TestADocumentUsesTheProjectsSchemas(t *testing.T) {
	m := repoOf(t, sharedJobFiles(nil))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	for name, wants := range map[string][]string{
		"rdk-managed/schemas/types.go":                       {"type Job struct", "type Part struct"},
		"rdk-managed/api/mail/calls.go":                      {"schemas.Job"},
		"handlers/worker/jobs_queue.go":                      {"schemas.Job"},
		"rdk-managed/openapi/core.json":                      {`"$ref": "#/components/schemas/Job"`, `"$ref": "#/components/schemas/Part"`},
		"rdk-managed/pipeline/openapi/api/openapi.yaml.json": {`"Part": {`, `"x-rdk-auth": "iam"`},
	} {
		for _, want := range wants {
			if text := fileText(t, m, name); !strings.Contains(text, want) {
				t.Errorf("%s has no %s:\n%s", name, want, text)
			}
		}
	}
	published := fileText(t, m, "rdk-managed/openapi/core.json")
	if strings.Contains(published, "$schema") || strings.Contains(published, ".yaml") {
		t.Errorf("the published document leads out of itself:\n%s", published)
	}
	// Another project reads it, as rdk fetch does.
	if d, err := openapi.Canonical([]byte(published), "core"); err != nil || string(d.Published) != published {
		t.Errorf("another project cannot read it: %v", err)
	}
	// The copy for the check goes when the document uses none of them.
	m.Files()["api/openapi.yaml"] = []byte(apiText)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if has(m, "rdk-managed/pipeline/openapi/api/openapi.yaml.json") || has(m, "rdk-managed/pipeline/openapi/api/openapi.yaml.places") {
		t.Error("the copy for the check is still there")
	}
}

// A mistake is said once, with the file that it is in.
func TestMistakesWithSchemasInADocument(t *testing.T) {
	for name, tt := range map[string]struct {
		change           map[string]string
		code, file, says string
		at               int
	}{
		"no such file":  {map[string]string{"schemas/job.yaml": "", "schemas/jobs.yaml": jobSchema(""), "rdk/jobs.yaml": queueWith("jobs", "worker", "schemas: [jobs]")}, diag.CodeAPIReference, "api/openapi.yaml", "schemas/job.yaml", 13},
		"a broken file": {map[string]string{"schemas/part.yaml": "type: object\n"}, diag.CodeSchemaInvalid, "schemas/part.yaml", "no description", 1},
		"what only an API refuses": {map[string]string{"schemas/part.yaml": "description: A part\ntype: object\nmaxProperties: 1\nproperties:\n  size: { type: integer, default: 1 }\n"},
			diag.CodeAPIName, "schemas/part.yaml", "with maxProperties", 5},
		"the name is taken": {map[string]string{"api/openapi.yaml": strings.Replace(sharedJobFiles(nil)["api/openapi.yaml"], "components: {", "components: { schemas: { Part: { type: string } },", 1)},
			diag.CodeAPIName, "api/openapi.yaml", "schemas/part.yaml gets the name Part", 5},
	} {
		t.Run(name, func(t *testing.T) {
			files := sharedJobFiles(tt.change)
			for file, text := range files {
				if text == "" {
					delete(files, file)
				}
			}
			_, err := Run(repoOf(t, files), "v")
			all := diagsOf(err)
			if len(all) == 0 {
				t.Errorf("got %v", err)
			}
			for i, d := range all {
				if d.Code != tt.code || d.File != tt.file || d.At != tt.at+i || !strings.Contains(d.Summary, tt.says) || d.Hint == "" {
					t.Errorf("got %+v", d)
				}
			}
		})
	}
}
