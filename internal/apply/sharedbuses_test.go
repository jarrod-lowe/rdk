package apply

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// newsFiles is a project with a bus that shares one of its two events, with the text of its entry.
func newsFiles(entry string, more map[string]string) map[string]string {
	files := map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/prod.yaml": envYAML("prod", "prod", "prod"),
		"rdk/news.yaml": "kind: event-bus\nname: news\ndescription: d\nsubscribe_permissions:\n" + entry,
		"rdk/people.yaml": "kind: dynamodb-table\nname: people\ndescription: d\nconnections:\n  news:\n" +
			"    - { event: joined, on: [added], reshape: { id: \"${new.id}\", home: { city: \"${new.city}\" } } }\n" +
			"    - { event: left, on: [removed], reshape: { id: \"${old.id}\" } }\n"}
	maps.Copy(files, more)
	return files
}

const ourApp = `{ name: ["app-${environment}-*"] }`

func TestMistakesWithSharedEvents(t *testing.T) {
	entry := func(events, roles, more string) string {
		return "  - events: [" + events + "]\n    granted_to_roles: [" + roles + "]\n" + more
	}
	data := map[string]string{"rdk/data.yaml": "kind: policy/data-classification\nname: data\ndescription: d\nclassifications:\n  internal: { description: d, regions: anywhere, can_become: [protected] }\n  protected: { description: d, regions: anywhere }\n"}
	classed := func(entry string) map[string]string {
		files := newsFiles(entry, data)
		for name, text := range files {
			if name == "rdk/people.yaml" || name == "rdk/news.yaml" {
				files[name] = strings.Replace(text, "description: d\n", "description: d\ndata_classification: protected\n", 1)
			}
		}
		return files
	}
	const first = "subscribe_permissions[0]"
	var many []string
	for i := range 300 {
		many = append(many, fmt.Sprintf(`{ name: ["the-deploy-role-of-application-%d-in-${environment}"], path: ["/teams/number-%d/"] }`, i, i))
	}
	for name, c := range map[string]struct {
		files map[string]string
		want  []string // code and field
	}{
		"fine":                     {newsFiles(entry("joined", ourApp, ""), nil), nil},
		"no entries":               {newsFiles("  []\n", nil), []string{diag.CodeEmptyField + " subscribe_permissions"}},
		"no events":                {newsFiles("  - granted_to_roles: ["+ourApp+"]\n", nil), []string{diag.CodeMissingField + " " + first + ".events"}},
		"an empty list of events":  {newsFiles(entry("", ourApp, ""), nil), []string{diag.CodeEmptyField + " " + first + ".events"}},
		"no roles":                 {newsFiles("  - events: [joined]\n", nil), []string{diag.CodeMissingField + " " + first + ".granted_to_roles"}},
		"an empty list of roles":   {newsFiles(entry("joined", "", ""), nil), []string{diag.CodeEmptyField + " " + first + ".granted_to_roles"}},
		"a role of nothing":        {newsFiles(entry("joined", "{}", ""), nil), []string{diag.CodeSubscribeRole + " " + first + ".granted_to_roles[0]"}},
		"a name that is no list":   {newsFiles(entry("joined", "{ name: app }", ""), nil), []string{diag.CodeFieldNotList + " " + first + ".granted_to_roles[0].name"}},
		"a tag that is no list":    {newsFiles(entry("joined", "{ tags: { team: a } }", ""), nil), []string{diag.CodeFieldNotList + " " + first + ".granted_to_roles[0].tags.team"}},
		"a * in a tag":             {newsFiles(entry("joined", "{ tags: { team: [\"a*\"] } }", ""), nil), []string{diag.CodeFieldBadFormat + " " + first + ".granted_to_roles[0].tags.team[0]"}},
		"a path with no end":       {newsFiles(entry("joined", "{ path: [/app] }", ""), nil), []string{diag.CodeFieldBadFormat + " " + first + ".granted_to_roles[0].path[0]"}},
		"a path in a name":         {newsFiles(entry("joined", "{ name: [app/x] }", ""), nil), []string{diag.CodeFieldBadFormat + " " + first + ".granted_to_roles[0].name[0]"}},
		"another placeholder":      {newsFiles(entry("joined", "{ name: [\"${account}\"] }", ""), nil), []string{diag.CodeTemplateSyntax + " " + first + ".granted_to_roles[0].name[0]"}},
		"an event that none sends": {newsFiles(entry("joined, jioned", ourApp, ""), nil), []string{diag.CodeEventUnknown + " " + first + ".events[1]"}},
		"a type that no one has":   {newsFiles(entry("joined", "{ name: { default: [a], staging: [b] } }", ""), nil), []string{diag.CodeEnvironmentTypeUnknown + " " + first + ".granted_to_roles[0].name.staging"}},
		"no value for a type":      {newsFiles(entry("joined", "{ tags: { team: { dev: [a] } } }", ""), nil), []string{diag.CodeEnvironmentValueMissing + " " + first + ".granted_to_roles[0].tags.team"}},
		"its own address":          {newsFiles(entry("joined", ourApp, ""), map[string]string{"rdk/addresses.yaml": "kind: published-addresses\nname: addresses\ndescription: d\naddresses:\n  news: { target: work }\n", "rdk/work.yaml": "kind: queue\nname: work\ndescription: d\n"}), []string{diag.CodeAddressDuplicate + " addresses.news"}},
		"a name no address can have": {map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "dev"),
			"rdk/news.yaml":   strings.Replace(newsFiles(entry("joined", ourApp, ""), nil)["rdk/news.yaml"], "name: news", "name: the--news", 1),
			"rdk/people.yaml": strings.Replace(newsFiles("", nil)["rdk/people.yaml"], "  news:", "  the--news:", 1)}, []string{diag.CodeNameNotPossible + " name", diag.CodeNameNotPossible + " name"}},
		"more than AWS takes":       {newsFiles(entry("joined", strings.Join(many, ", "), ""), nil), []string{diag.CodeSubscribeTooLarge + " subscribe_permissions"}},
		"the same everywhere":       {newsFiles(entry("joined", "{ name: [app] }", ""), map[string]string{"rdk/buses.yaml": "kind: policy/event-bus\nname: buses\ndescription: d\nfindings: { role_in_every_environment: error }\n"}), []string{diag.CodeRoleEverywhere + " " + first + ".granted_to_roles[0]"}},
		"a level that there is not": {newsFiles(entry("joined", ourApp, ""), map[string]string{"rdk/buses.yaml": "kind: policy/event-bus\nname: buses\ndescription: d\nfindings: { role_in_every_environment: off }\n"}), []string{diag.CodeFieldNotInChoices + " findings.role_in_every_environment"}},
		"another finding":           {newsFiles(entry("joined", ourApp, ""), map[string]string{"rdk/buses.yaml": "kind: policy/event-bus\nname: buses\ndescription: d\nfindings: { too_slow: error }\n"}), []string{diag.CodeUnknownField + " findings.too_slow"}},
		"findings of another kind":  {newsFiles(entry("joined", ourApp, ""), map[string]string{"rdk/queues.yaml": "kind: policy/queue\nname: queues\ndescription: d\nfindings: { role_in_every_environment: error }\n"}), []string{diag.CodeUnknownField + " findings"}},

		"the bus's classification":           {classed(entry("joined", ourApp, "")), nil},
		"lowered":                            {classed(entry("joined", ourApp, "    data_classification: internal\n    classification_lowered_from: [protected]\n    classification_reason: Only the ID and the city\n")), nil},
		"lowered without saying so":          {classed(entry("joined", ourApp, "    data_classification: internal\n    classification_reason: Only the ID\n")), []string{diag.CodeStatementLoweredFrom + " " + first + ".data_classification"}},
		"lowered with no reason":             {classed(entry("joined", ourApp, "    data_classification: internal\n    classification_lowered_from: [protected]\n")), []string{diag.CodeStatementNoReason + " " + first + ".data_classification"}},
		"a classification that there is not": {classed(entry("joined", ourApp, "    data_classification: intern\n    classification_reason: Only the ID\n")), []string{diag.CodePolicyEntryUnknown + " " + first + ".data_classification"}},
		"one event with two":                 {classed(entry("joined", ourApp, "") + entry("left, joined", `{ name: ["b-${environment}"] }`, "    data_classification: internal\n    classification_lowered_from: [protected]\n    classification_reason: Only the ID\n")), []string{diag.CodeSubscribeClassesDiffer + " subscribe_permissions[1].events[1]"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, c.files), "v")
			var got []string
			for _, d := range diagnosticsIn(err) {
				got = append(got, d.Code+" "+d.Field)
				if d.Hint == "" && d.Code != diag.CodeFieldNotInChoices {
					t.Errorf("no hint: %+v", d)
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q\n%v", got, c.want, err)
			}
		})
	}
}

func diagnosticsIn(err error) []*diag.Error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		var out []*diag.Error
		for _, e := range j.Unwrap() {
			out = append(out, diagnosticsIn(e)...)
		}
		return out
	}
	var d *diag.Error
	if errors.As(err, &d) {
		return []*diag.Error{d}
	}
	return nil
}

// Without a policy it is a warning, and the apply goes on.
func TestARoleInEveryEnvironmentIsAWarning(t *testing.T) {
	for levels, want := range map[string]int{"": 1, "warning": 1, "ignore": 0} {
		files := newsFiles("  - { events: [joined], granted_to_roles: [{ name: [app] }] }\n", nil)
		if levels != "" {
			files["rdk/buses.yaml"] = "kind: policy/event-bus\nname: buses\ndescription: d\nfindings: { role_in_every_environment: " + levels + " }\n"
		}
		result, err := Run(repoOf(t, files), "v")
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for _, w := range result.Warnings {
			if w.Code == diag.CodeRoleEverywhere {
				got++
			}
		}
		if got != want {
			t.Errorf("%q: %d warnings, want %d", levels, got, want)
		}
	}
}

// What other projects read, and what goes when the bus is not shared any more.
func TestTheFileOfSharedEvents(t *testing.T) {
	const file = "rdk-managed/events/news.json"
	m := repoOf(t, newsFiles("  - { events: [joined], granted_to_roles: ["+ourApp+"] }\n", nil))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	var got any
	if err := json.Unmarshal([]byte(fileText(t, m, file)), &got); err != nil {
		t.Fatal(err)
	}
	none := map[string]any{}
	want := map[string]any{"version": 1.0, "project": "demo", "bus": "news", "events": map[string]any{
		"joined": map[string]any{"fields": map[string]any{"id": none, "home": map[string]any{"fields": map[string]any{"city": none}}}}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	if text := fileText(t, m, "rdk-managed/terraform/environments/prod.tfvars.json"); !strings.Contains(text, "app-prod-*") || strings.Contains(text, "app-dev-*") {
		t.Errorf("the policy of production: %s", text)
	}
	if call := moduleInputs(t, m.ReadFile, "news"); call["subscribe_policy"] == nil {
		t.Errorf("the bus has no policy: %v", call)
	}
	bus := strings.Split(fileText(t, m, "rdk/news.yaml"), "subscribe_permissions")[0]
	m.Files()["rdk/news.yaml"] = []byte(bus)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	for name := range m.Files() {
		if name == file || strings.Contains(name, "event-bus/sharing") || strings.Contains(name, "modules/published-addresses") {
			t.Errorf("%s is still there", name)
		}
	}
	if call := moduleInputs(t, m.ReadFile, "news"); call["subscribe_policy"] != nil {
		t.Errorf("the bus still has a policy: %v", call)
	}
}

// The schema of each shared event goes with it, and what several refer to is there once. What the unshared event has stays here.
func TestTheSchemasOfSharedEvents(t *testing.T) {
	const entry = "  - { events: [joined, moved, plain], granted_to_roles: [" + ourApp + "] }\n"
	object := func(description, properties string) string {
		return "description: " + description + "\ntype: object\nproperties: " + properties + "\n"
	}
	files := newsFiles(entry, map[string]string{
		"go.mod":               "module example.com/demo\n\ngo 1.25.0\n",
		"schemas/joined.yaml":  object("Someone joined", "{ type: { const: joined }, id: { type: string }, home: { $ref: home.yaml } }") + "required: [type, id]\n",
		"schemas/moved.yaml":   object("Someone moved", "{ to: { $ref: home.yaml } }"),
		"schemas/home.yaml":    object("Where someone lives", "{ city: { type: string } }"),
		"schemas/left.yaml":    object("Someone left", "{ id: { type: string }, why: { $ref: reasons.yaml } }"),
		"schemas/reasons.yaml": "description: Why people leave\ntype: string\n",
		"rdk/people.yaml": "kind: dynamodb-table\nname: people\ndescription: d\nconnections:\n  news:\n" +
			"    - { event: joined, schemas: [joined], on: [added], reshape: { id: \"${new.id}\", home: { city: \"${new.city}\" } } }\n" +
			"    - { event: moved, schemas: [moved], on: [changed], reshape: { to: { city: \"${new.city}\" } } }\n" +
			"    - { event: plain, on: [changed], reshape: { id: \"${new.id}\" } }\n" +
			"    - { event: left, schemas: [left], on: [removed], reshape: { id: \"${old.id}\" } }\n",
	})
	m := repoOf(t, files)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	type fields = map[string]any
	var got fields
	if err := json.Unmarshal([]byte(fileText(t, m, "rdk-managed/events/news.json")), &got); err != nil {
		t.Fatal(err)
	}
	none, text, home := fields{}, fields{"type": "string"}, fields{"$ref": "#/$defs/home"}
	want := fields{"version": 1.0, "project": "demo", "bus": "news",
		"$defs": fields{
			"home": fields{"description": "Where someone lives", "type": "object", "properties": fields{"city": text}},
			"joined": fields{"description": "Someone joined", "type": "object", "required": []any{"type", "id"},
				"properties": fields{"type": fields{"const": "joined"}, "id": text, "home": home}},
			"moved": fields{"description": "Someone moved", "type": "object", "properties": fields{"to": home}}},
		"events": fields{
			"joined": fields{"fields": fields{"type": none, "id": none, "home": fields{"fields": fields{"city": none}}},
				"schema": fields{"$ref": "#/$defs/joined"}},
			"moved": fields{"fields": fields{"to": fields{"fields": fields{"city": none}}},
				"schema": fields{"$ref": "#/$defs/moved"}},
			"plain": fields{"fields": fields{"id": none}},
		}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}

	files["schemas/moved.yaml"] = object("Someone moved", "{ to: { $ref: '#/x-parts/to' } }") + "x-parts: { to: { $ref: home.yaml } }\n"
	_, err := Run(repoOf(t, files), "v")
	ds := diagnosticsIn(err)
	if len(ds) != 1 || ds[0].Code != diag.CodeSchemaInvalid || ds[0].File != "schemas/moved.yaml" {
		t.Errorf("a part in no place for a schema: %v", err)
	}
}
