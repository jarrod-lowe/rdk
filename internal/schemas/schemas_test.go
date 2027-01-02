package schemas

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func load(t *testing.T, files map[string]string) (Set, []diag.Diagnostic) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, "schemas", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := repofs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return Load(store)
}

func mustLoad(t *testing.T, files map[string]string) Set {
	t.Helper()
	set, ds := load(t, files)
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	return set
}

func job(consts string) string {
	return "description: A job\ntype: object\nrequired: [task, id]\nproperties:\n  id: { type: string }\n  task: { " + consts + " }\n"
}

func TestLoad(t *testing.T) {
	if set, ds := load(t, nil); len(ds) > 0 || len(set.Names()) > 0 || set.Has("a") || set.File("a") != "" {
		t.Errorf("a project without the directory has %v and %v", set.Names(), ds)
	}
	set, ds := load(t, map[string]string{"b.yaml": "description: B\ntype: string\n", "a.json": `{"description": "A", "type": "string"}`, ".gitkeep": "", "old.yaml.disabled": "x: y", "README.md": "# Ours", "more/c.yaml": "x: y"})
	if got := set.Names(); !slices.Equal(got, []string{"a", "b"}) || set.File("a") != "schemas/a.json" || len(set.GoFiles()) != 1 {
		t.Errorf("it has %v", got)
	}
	got := map[string]string{}
	for _, d := range ds {
		got[d.File] = d.Code
		if !d.IsWarning() || d.Hint == "" || strings.Contains(d.Summary+d.Hint, "definition") {
			t.Errorf("%+v", d)
		}
	}
	want := map[string]string{"schemas/.gitkeep": diag.CodeMachineFile, "schemas/old.yaml.disabled": diag.CodeSetAside, "schemas/README.md": diag.CodeSchemaFileIgnored, "schemas/more": diag.CodeSchemaFileIgnored}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the warnings are %v", got)
	}
}

func TestLoadRefuses(t *testing.T) {
	const fine = "description: A\ntype: string\n"
	for name, tc := range map[string]struct {
		files map[string]string
		code  string
		file  string
		line  int
	}{
		"another ending":     {map[string]string{"a.yml": fine}, diag.CodeSchemaName, "schemas/a.yml", 0},
		"capital letters":    {map[string]string{"IndexJob.yaml": fine}, diag.CodeSchemaName, "schemas/IndexJob.yaml", 0},
		"one name twice":     {map[string]string{"a.yaml": fine, "a.json": "{}"}, diag.CodeSchemaName, "schemas/a.yaml", 0},
		"one type twice":     {map[string]string{"a-1.yaml": fine, "a1.yaml": fine}, diag.CodeSchemaName, "schemas/a1.yaml", 1},
		"not YAML":           {map[string]string{"a.yaml": "a: ]\n"}, diag.CodeSchemaInvalid, "schemas/a.yaml", 1},
		"no description":     {map[string]string{"a.yaml": "type: string\n"}, diag.CodeSchemaInvalid, "schemas/a.yaml", 1},
		"a wrong $ref":       {map[string]string{"a.yaml": "description: A\n$ref: b.yaml\n"}, diag.CodeSchemaInvalid, "schemas/a.yaml", 2},
		"what rdk lacks":     {map[string]string{"a.yaml": fine + "not: { const: b }\n"}, diag.CodeSchemaUnsupported, "schemas/a.yaml", 3},
		"no classification":  {map[string]string{"a.yaml": fine + "x-rdk-data-classification: 3\n"}, diag.CodeSchemaInvalid, "schemas/a.yaml", 3},
		"a default's length": {map[string]string{"a.yaml": fine + "default: abc\nmaxLength: 2\n"}, diag.CodeSchemaName, "schemas/a.yaml", 1},
	} {
		t.Run(name, func(t *testing.T) {
			set, ds := load(t, tc.files)
			if len(set.Names()) > 0 {
				t.Errorf("it has %v", set.Names())
			}
			if len(ds) != 1 || ds[0].Code != tc.code || ds[0].File != tc.file || ds[0].At != tc.line || ds[0].Hint == "" {
				t.Errorf("got %+v", ds)
			}
		})
	}
}

func TestToldApart(t *testing.T) {
	set := mustLoad(t, map[string]string{
		"index.yaml": job("const: index"), "remove.yaml": job("const: remove"), "again.yaml": job("const: index"),
		"number.yaml": job("const: 3"), "open.yaml": job("type: string"), "alias.yaml": "description: Another name\n$ref: remove.yaml\n",
		"maybe.yaml": strings.Replace(job("const: other"), "[task, id]", "[id]", 1), "text.yaml": "description: A text\ntype: string\n",
	})
	for _, tc := range []struct {
		names  []string
		field  string
		values []string
	}{
		{[]string{"index", "remove"}, "task", []string{"index", "remove"}},
		{[]string{"alias", "index"}, "task", []string{"remove", "index"}},
		{[]string{"index", "again"}, "", nil},
		{[]string{"index", "number"}, "", nil},
		{[]string{"index", "open"}, "", nil},
		{[]string{"index", "maybe"}, "", nil},
		{[]string{"index", "text"}, "", nil},
		{[]string{"index", "none"}, "", nil},
		{nil, "", nil},
	} {
		field, values, ok := set.ToldApart(tc.names)
		if field != tc.field || !slices.Equal(values, tc.values) || ok != (tc.field != "") {
			t.Errorf("%v: %q, %v, %v", tc.names, field, values, ok)
		}
	}
}

const order = `description: An order
type: object
required: [type, id, total, lines]
properties:
  type: { const: order }
  id: { type: string, maxLength: 20 }
  total:
    type: object
    required: [unit, now]
    properties:
      unit: { const: 100 }
      now: { type: number }
  lines:
    type: array
    uniqueItems: true
    items: { type: string }
  gone:
    type: object
    required: [really]
    properties:
      really: { const: true }
  sort: { const: big }
  by-name: { type: object, additionalProperties: { $ref: part.yaml } }
  before: { anyOf: [{ $ref: part.yaml }, { type: 'null' }] }
  at: { type: string, format: date-time }
`

const partYAML = "description: A part\ntype: object\nrequired: [kind]\nproperties:\n  kind: { const: part }\n"

func TestFillIn(t *testing.T) {
	set := mustLoad(t, map[string]string{"order.yaml": order, "part.yaml": partYAML})
	given := map[string]any{"id": "a", "total": map[string]any{"now": 1}, "by-name": map[string]any{"x": map[string]any{}}, "before": nil, "strange": 1}
	got := set.FillIn("order", given)
	want := map[string]any{"type": "order", "id": "a", "total": map[string]any{"now": 1, "unit": int64(100)}, "by-name": map[string]any{"x": map[string]any{"kind": "part"}}, "before": nil, "strange": 1}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if len(given) != 5 || len(given["total"].(map[string]any)) != 1 {
		t.Errorf("what was given changed: %v", given)
	}
	if got := set.FillIn("order", "text"); got != "text" {
		t.Errorf("a text became %v", got)
	}
	if got := set.FillIn("none", given); !reflect.DeepEqual(got, given) {
		t.Errorf("without a schema it became %v", got)
	}
}

func TestCheck(t *testing.T) {
	set := mustLoad(t, map[string]string{"order.yaml": order, "part.yaml": partYAML})
	unknown := func(s string) bool { return strings.HasPrefix(s, "${") }
	fine := func() map[string]any {
		return map[string]any{"type": "order", "id": "a", "total": map[string]any{"unit": 100, "now": "${new.total}"}, "lines": []any{"${new.a}", "${new.a}"}}
	}
	for name, tc := range map[string]struct {
		change func(m map[string]any)
		at     string
		says   string
	}{
		"fine":                       {func(map[string]any) {}, "", ""},
		"all unknown":                {func(m map[string]any) { m["total"], m["lines"], m["at"] = "${a}", "${b}", "${c}" }, "", ""},
		"null":                       {func(m map[string]any) { m["before"] = nil }, "", ""},
		"a missing field":            {func(m map[string]any) { delete(m, "id") }, ".id", "the schema requires it"},
		"a missing field inside":     {func(m map[string]any) { m["total"] = map[string]any{"unit": 100} }, ".total.now", "the schema requires it"},
		"an unknown field":           {func(m map[string]any) { m["idd"] = 1 }, ".idd", `did you mean "id"?`},
		"another fixed value":        {func(m map[string]any) { m["type"] = "secret" }, ".type", "order"},
		"another fixed value inside": {func(m map[string]any) { m["by-name"] = map[string]any{"x": map[string]any{"kind": "b"}} }, ".by-name.x.kind", "part"},
		"where null can be":          {func(m map[string]any) { m["before"] = map[string]any{"kind": "b"} }, ".before.kind", "part"},
		"a fixed value from a row":   {func(m map[string]any) { m["type"] = "${new.type}" }, ".type", "the fixed value order"},
		"another type":               {func(m map[string]any) { m["id"] = 7 }, ".id", "string"},
		"a text that is too long":    {func(m map[string]any) { m["id"] = strings.Repeat("a", 21) }, ".id", "20"},
		"in a list":                  {func(m map[string]any) { m["lines"] = []any{"a", 2} }, ".lines[1]", "string"},
		"a mapping for a text":       {func(m map[string]any) { m["id"] = map[string]any{"a": "${new.a}"} }, ".id", "string"},
		"no time":                    {func(m map[string]any) { m["at"] = "today" }, ".at", "date-time"},
	} {
		t.Run(name, func(t *testing.T) {
			m := fine()
			tc.change(m)
			got := set.Check("order", m, unknown)
			if tc.says == "" {
				if len(got) > 0 {
					t.Errorf("got %+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].At != tc.at || !strings.Contains(got[0].Summary+got[0].Hint, tc.says) || got[0].Hint == "" {
				t.Errorf("got %+v", got)
			}
		})
	}
}

// A field whose name has a slash is not one inside another, so a value that is not known hides nothing there.
func TestCheckWithASlashInAName(t *testing.T) {
	set := mustLoad(t, map[string]string{"odd.yaml": `description: Odd names
type: object
properties:
  a/b: { type: integer }
  a: { type: object, properties: { b: { type: integer } } }
`})
	got := set.Check("odd", map[string]any{"a/b": "${new.x}", "a": map[string]any{"b": "bad"}}, func(s string) bool { return strings.HasPrefix(s, "${") })
	if len(got) != 1 || got[0].At != ".a.b" {
		t.Errorf("got %+v", got)
	}
}

// other is a source, as another repository is one.
type other struct {
	name  string
	files map[string]string
}

func (o other) Name() string { return o.name }

func (o other) Files() []openapi.SchemaFile {
	var out []openapi.SchemaFile
	for _, name := range slices.Sorted(maps.Keys(o.files)) {
		out = append(out, openapi.SchemaFile{Path: "rdk-fetched/" + o.name + "/" + name, Raw: []byte(o.files[name])})
	}
	return out
}

func TestLoadWithSources(t *testing.T) {
	store := repofs.NewMem()
	store.Files()["schemas/index.yaml"] = []byte(job("const: ours"))
	set, ds := Load(store, other{"mailer", map[string]string{"index.yaml": job("const: theirs") + "x-rdk-data-classification: secret\n", "more.json": `{"description": "B", "type": "string"}`}}, other{name: "empty"})
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	if got := set.Names(); !slices.Equal(got, []string{"index", "mailer/index", "mailer/more"}) {
		t.Errorf("%q", got)
	}
	if got := set.File("mailer/index"); got != "rdk-fetched/mailer/index.yaml" {
		t.Error(got)
	}
	if set.Has("more") || set.Has("other/index") || !set.Has("mailer/more") {
		t.Error("a name without its source is another schema")
	}
	if field, values, apart := set.ToldApart([]string{"index", "mailer/index"}); !apart || field != "task" || !slices.Equal(values, []string{"ours", "theirs"}) {
		t.Errorf("%s, %q, %v", field, values, apart)
	}
	if ours, theirs := set.Classes("index"), set.Classes("mailer/index"); len(ours) != 0 || len(theirs) == 0 {
		t.Errorf("%+v, %+v", ours, theirs)
	}
	if got := slices.Sorted(maps.Keys(set.GoFiles())); !slices.Equal(got, []string{"mailer/types.go", "types.go"}) {
		t.Errorf("%q", got)
	}
}

// What a stranger wrote is in the message, and can do nothing to a terminal.
func TestLoadRefusesWhatASourceHas(t *testing.T) {
	for name, tt := range map[string]struct {
		files map[string]string
		says  string
	}{
		"one name twice":   {map[string]string{"a.yaml": "description: A\ntype: string\n", "a.json": "{}"}, "too"},
		"no $ref to ours":  {map[string]string{"a.yaml": "description: A\n$ref: ../../schemas/index.yaml\n"}, ""},
		"another of them":  {map[string]string{"a.yaml": "description: A\ntype: \"\\e[31m\"\n"}, ""},
		"a name with text": {map[string]string{"a.yaml": "description: A\ntype: object\nproperties: { \"a\\e[31m`\": { type: string } }\n"}, ""},
	} {
		source := other{"mailer", tt.files}
		if ds := Check(source); len(ds) == 0 {
			t.Errorf("%s: Check says nothing", name)
		}
		store := repofs.NewMem()
		store.Files()["schemas/index.yaml"] = []byte(job("const: ours"))
		set, ds := Load(store, source)
		if len(ds) == 0 || len(set.Names()) > 0 {
			t.Errorf("%s: %v, %+v", name, set.Names(), ds)
			continue
		}
		text := ds[0].Summary + ds[0].Hint
		if ds[0].Code != diag.CodeFetchedUnusable || !strings.HasPrefix(ds[0].File, "rdk-fetched/mailer/") || !strings.Contains(text, tt.says) || !strings.Contains(text, "take another version of mailer") || strings.Contains(text, "\x1b") {
			t.Errorf("%s: %+v", name, ds[0])
		}
	}
}

// Other projects get the schemas of events in one file, which has the source's name in front of a schema's.
func TestBundledHasTheSchemasOfSourcesToo(t *testing.T) {
	t.Parallel()
	const mine = "description: An order\ntype: object\nproperties: { to: { $ref: address.yaml } }\n"
	storeOf := func(files map[string]string) repofs.Store {
		store := repofs.NewMem()
		for name, text := range files {
			store.Files()["schemas/"+name] = []byte(text)
		}
		return store
	}
	files := map[string]string{"order.yaml": mine, "address.yaml": "description: A\ntype: string\n"}
	set, ds := Load(storeOf(files), other{"my-mailer", map[string]string{"order.yaml": mine, "address.yaml": "description: A\ntype: integer\n", "unused.yaml": "description: A\ntype: string\n"}})
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	got, err := set.Bundled([]string{"order", "my-mailer/order"})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"order": `"$ref":"#/$defs/address"`, "address": `"string"`,
		"my-mailer-order": `"$ref":"#/$defs/my-mailer-address"`, "my-mailer-address": `"integer"`,
	} {
		if !strings.Contains(string(got[name]), want) {
			t.Errorf("%s: %s, want %s", name, got[name], want)
		}
	}
	if len(got) != 4 {
		t.Errorf("got %d schemas: %v", len(got), got)
	}

	files["my-mailer-order.yaml"] = mine
	set, _ = Load(storeOf(files), other{"my-mailer", map[string]string{"order.yaml": "description: A\ntype: string\n"}})
	_, err = set.Bundled([]string{"my-mailer-order", "my-mailer/order"})
	var wrong *diag.Error
	if !errors.As(err, &wrong) || wrong.Diagnostic.Code != diag.CodeSchemaName || wrong.Diagnostic.File != "schemas/my-mailer-order.yaml" {
		t.Errorf("two with one name: %v", err)
	}
}
