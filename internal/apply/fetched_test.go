package apply

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

const (
	theirsYAML = "kind: external-api\nname: mailer\ndescription: Sends mail\nproject: acme-mail\naddress: api\nopenapi: https://example.com/openapi.json\n"
	theirCopy  = "rdk-fetched/mailer/openapi.json"
	theirText  = `{"openapi": "3.1.0", "info": {"title": "t", "version": "1"},
 "components": {"securitySchemes": {"aws": {"type": "http", "scheme": "aws4-hmac-sha256"}}},
 "paths": {"/letters": {"post": {"operationId": "sendLetter", "security": [{"aws": []}], "responses": {"200": {"description": "d"}}}},
  "/health": {"get": {"operationId": "getHealth", "security": [], "responses": {"200": {"description": "d"}}}}}}`
)

// clientFiles is a function that calls another project's API, with changes. An empty text removes.
func clientFiles(change map[string]string) map[string]string {
	files := map[string]string{
		"go.mod": "module example.com/client\n\ngo 1.26\n", "rdk/config.yaml": "kind: config\nname: client\n",
		"rdk/dev.yaml": envYAML("dev", "dev", "workloads-dev"), "rdk/prod.yaml": envYAML("prod", "prod", "workloads-prod"),
		"rdk/mailer.yaml": theirsYAML, theirCopy: theirText,
		"rdk/post.yaml": "kind: lambda\nname: post\ndescription: d\ninput: { type: In }\noutput: { type: Out }\nconnections: { mailer: [{ calls: [sendLetter] }] }\n",
	}
	maps.Copy(files, change)
	maps.DeleteFunc(files, func(_, text string) bool { return text == "" })
	return files
}

func TestApplyReadsTheCopyOfAnotherProjectsDocument(t *testing.T) {
	const byType = "openapi: { default: https://example.com/openapi.json, prod: https://example.com/prod.json }"
	perType := strings.Replace(theirsYAML, "openapi: https://example.com/openapi.json", byType, 1)
	for name, c := range map[string]struct {
		change map[string]string
		codes  []string
		says   string
	}{
		"as it should be": {},
		"a copy for each type": {change: map[string]string{"rdk/mailer.yaml": perType, theirCopy: "",
			"rdk-fetched/mailer/openapi.default.json": theirText, "rdk-fetched/mailer/openapi.prod.json": theirText}},
		"no copy":              {map[string]string{theirCopy: ""}, []string{diag.CodeFetchedMissing}, "run rdk fetch mailer"},
		"no copy of one type":  {map[string]string{"rdk/mailer.yaml": perType, "rdk-fetched/mailer/openapi.default.json": theirText}, []string{diag.CodeFetchedMissing}, "rdk-fetched/mailer/openapi.prod.json"},
		"another sort of file": {map[string]string{theirCopy: "<html>\x1b[31m"}, []string{diag.CodeFetchedUnusable}, "run rdk fetch mailer"},
		"no value for prod": {map[string]string{"rdk/mailer.yaml": strings.NewReplacer("default:", "dev:", "prod:", "stage:").Replace(perType)},
			[]string{diag.CodeEnvironmentValueMissing}, "prod"},
		"an unknown type":   {map[string]string{"rdk/mailer.yaml": strings.Replace(perType, "prod:", "test:", 1)}, []string{diag.CodeEnvironmentTypeUnknown}, "test"},
		"an unknown call":   {map[string]string{"rdk/post.yaml": strings.Replace(clientFiles(nil)["rdk/post.yaml"], "sendLetter", "sendLeter", 1)}, []string{diag.CodeConnectionCallUnknown}, "sendLetter"},
		"a call for anyone": {map[string]string{"rdk/post.yaml": strings.Replace(clientFiles(nil)["rdk/post.yaml"], "sendLetter", "getHealth", 1)}, []string{diag.CodeConnectionCallOpen}, "getHealth"},
	} {
		t.Run(name, func(t *testing.T) {
			m := repoOf(t, clientFiles(c.change))
			before := maps.Clone(m.Files())
			res, err := Run(m, "test")
			if len(c.codes) > 0 {
				wantCodes(t, err, c.codes...)
				d := diagOf(t, err)
				if text := d.Summary + d.Hint; !strings.Contains(text, c.says) || strings.Contains(text, "\x1b") {
					t.Errorf("%+v does not say %q", d, c.says)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range res.Warnings {
				if w.Code == diag.CodeFetchedUnwanted {
					t.Errorf("%+v", w)
				}
			}
			for name, text := range m.Files() {
				if strings.HasPrefix(name, "rdk-fetched/") && string(before[name]) != string(text) {
					t.Errorf("apply wrote %s", name)
				}
			}
		})
	}
}

// Apply says that a copy is not wanted, and leaves it. What rdk fetch would not have made is not
// its business.
func TestCopiesThatNoDefinitionWants(t *testing.T) {
	extra := map[string]string{
		"rdk-fetched/mailer/openapi.prod.json": "{}", "rdk-fetched/gone/openapi.json": "{}",
		"rdk-fetched/README.md": "mine", "rdk-fetched/mailer/.gitattributes": "mine",
	}
	m := repoOf(t, clientFiles(extra))
	res, err := Run(m, "test")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range res.Warnings {
		if w.Code == diag.CodeFetchedUnwanted {
			got = append(got, w.File)
		}
	}
	if want := []string{"rdk-fetched/gone/openapi.json", "rdk-fetched/mailer/openapi.prod.json"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	for name := range extra {
		if _, err := m.ReadFile(name); err != nil {
			t.Error(err)
		}
	}
}

func TestUsesAreTheConnectionsToADefinition(t *testing.T) {
	m := repoOf(t, clientFiles(nil))
	defs, _, err := parse.Dir(m, DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	uses, err := Uses(m, defs)
	if err != nil || len(uses["mailer"]) != 1 {
		t.Fatalf("%v, %v", uses, err)
	}
	if calls, _ := uses["mailer"][0]["calls"].([]string); !slices.Equal(calls, []string{"sendLetter"}) {
		t.Errorf("%v", uses)
	}
	m = repoOf(t, clientFiles(map[string]string{theirCopy: ""}))
	_, err = Uses(m, defs)
	wantCodes(t, err, diag.CodeFetchedMissing)
}
