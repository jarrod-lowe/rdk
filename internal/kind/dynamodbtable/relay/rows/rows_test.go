package rows

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func read(t *testing.T, text string) map[string]Value {
	t.Helper()
	var row map[string]Value
	if err := json.Unmarshal([]byte(text), &row); err != nil {
		t.Fatal(err)
	}
	return row
}

func from(path ...string) Shape { return Shape{From: path} }

func TestWriteGivesEachTypeAsPlainJSON(t *testing.T) {
	r := Record{}
	r.Change.New = read(t, `{
		"text": {"S": "a \"<b>\" & \u2028 \ufffe\uffff é"}, "empty": {"S": ""},
		"number": {"N": "123456789012345678901234567890.12345678"}, "small": {"N": "-1E-130"},
		"yes": {"BOOL": true}, "no": {"BOOL": false}, "null": {"NULL": true}, "binary": {"B": "aGk="},
		"map": {"M": {"z": {"N": "1"}, "a": {"M": {}}}}, "list": {"L": [{"S": "x"}, {"L": []}, {"N": "2"}]},
		"texts": {"SS": ["b", "a"]}, "numbers": {"NS": ["1", "2.50"]}, "binaries": {"BS": ["aGk="]}}`)
	for field, want := range map[string]string{
		"text":    `"a \"<b>\" & \u2028 \ufffe\uffff é"`,
		"empty":   `""`,
		"number":  `123456789012345678901234567890.12345678`,
		"small":   `-1E-130`,
		"yes":     `true`,
		"no":      `false`,
		"null":    `null`,
		"binary":  `"aGk="`,
		"map":     `{"a":{},"z":1}`,
		"list":    `["x",[],2]`,
		"texts":   `["b","a"]`,
		"numbers": `[1,2.50]`, "binaries": `["aGk="]`,
	} {
		e := Event{Shape: Shape{Fields: map[string]Shape{"v": from(New, field)}}}
		got, missing := e.Write(r)
		if string(got) != `{"v":`+want+`}` || missing != nil || !json.Valid(got) {
			t.Errorf("%s is %s, want %s; missing %v", field, got, want, missing)
		}
	}
}

func TestWritePutsTheEventTogether(t *testing.T) {
	r := Record{}
	r.Change.New = read(t, `{"id": {"S": "1"}, "in": {"M": {"side": {"N": "2"}}}}`)
	r.Change.Old = read(t, `{"id": {"S": "0"}}`)
	fixed := func(v Value) Shape { return Shape{Fixed: &v} }
	e := Event{Shape: Shape{Fields: map[string]Shape{
		"id": from(New, "id"), "was": from(Old, "id"), "gone": from(Old, "in", "side"), "deep": from(New, "id", "x"),
		"source": fixed(Value{Type: Text, Text: "shop"}), "version": fixed(Value{Type: Number, Text: "2"}), "test": fixed(Value{Type: Bool}),
		"list":  {Items: []Shape{from(New, "no"), from(New, "in", "side"), fixed(Value{Type: Text, Text: "x"})}},
		"empty": {Fields: map[string]Shape{"a": from(New, "no")}},
		`q"`:    from(New, "id"),
	}}}
	got, missing := e.Write(r)
	want := `{"empty":{},"id":"1","list":[2,"x"],"q\"":"1","source":"shop","test":false,"version":2,"was":"0"}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if want := []string{"new.id.x", "new.no", "old.in.side", "new.no"}; !slices.Equal(missing, want) {
		t.Errorf("missing %v, want %v", missing, want)
	}
}

func TestWhatHappened(t *testing.T) {
	const image = `{"PK": {"S": "a"}}`
	service := `"userIdentity": {"type": "Service", "principalId": "dynamodb.amazonaws.com"}, `
	for text, want := range map[string]string{
		`{"dynamodb": {"NewImage": ` + image + `}}`:                                                                            Added,
		`{"dynamodb": {"NewImage": ` + image + `, "OldImage": ` + image + `}}`:                                                 Changed,
		`{"userIdentity": null, "dynamodb": {"OldImage": ` + image + `}}`:                                                      Removed,
		`{` + service + `"dynamodb": {"OldImage": ` + image + `}}`:                                                             Expired,
		`{` + service + `"dynamodb": {"NewImage": ` + image + `}}`:                                                             Added,
		`{"userIdentity": {"type": "Service", "principalId": "other.amazonaws.com"}, "dynamodb": {"OldImage": ` + image + `}}`: Removed,
		`{"dynamodb": {}}`: "",
	} {
		var r Record
		if err := json.Unmarshal([]byte(text), &r); err != nil {
			t.Fatal(err)
		}
		if got, err := r.What(); got != want || (err != nil) != (want == "") {
			t.Errorf("%s is %q (%v), want %q", text, got, err, want)
		}
	}
}

func TestChanged(t *testing.T) {
	r := Record{}
	r.Change.New = read(t, `{"same": {"S": "a"}, "text": {"S": "b"}, "type": {"S": "1"}, "new": {"NULL": true}, "zeros": {"N": "1.0"},
		"set": {"SS": ["a", "b"]}, "other": {"SS": ["a", "c"]}, "list": {"L": [{"S": "a"}, {"S": "b"}]}, "in": {"M": {"a": {"N": "1"}, "b": {"N": "2"}}}, "yes": {"BOOL": true}}`)
	r.Change.Old = read(t, `{"same": {"S": "a"}, "text": {"S": "a"}, "type": {"N": "1"}, "gone": {"S": "a"}, "zeros": {"N": "1"},
		"set": {"SS": ["b", "a"]}, "other": {"SS": ["a", "b"]}, "list": {"L": [{"S": "b"}, {"S": "a"}]}, "in": {"M": {"a": {"N": "1"}, "b": {"N": "3"}}}, "yes": {"BOOL": false}}`)
	for path, want := range map[string]bool{
		"same": false, "text": true, "type": true, "new": true, "gone": true, "never": false, "zeros": false, "yes": true,
		"set": false, "other": true, "list": true, "in": true, "in.a": false, "in.b": true, "in.c": false, "same.x": false,
	} {
		e := Event{On: []string{Changed}, Refine: &Tests{Changed: [][]string{strings.Split(path, ".")}}}
		if got := e.Wants(Changed, r); got != want {
			t.Errorf("%s changed: %v, want %v", path, got, want)
		}
	}
	either := Event{On: []string{Changed}, Refine: &Tests{Changed: [][]string{{"same"}, {"text"}}}}
	if !either.Wants(Changed, r) {
		t.Error("one of two fields changed, and there is no event")
	}
}

func TestFilterAndRefineBothHaveToPass(t *testing.T) {
	r := Record{}
	r.Change.New = read(t, `{"a": {"S": "x"}}`)
	r.Change.Old = read(t, `{"a": {"S": "y"}}`)
	is := func(copyName, text string) *Tests {
		f := map[string]Field{"a": {Any: []Test{{Equals: &Value{Type: Text, Text: text}}}}}
		if copyName == New {
			return &Tests{New: f}
		}
		return &Tests{Old: f}
	}
	for _, c := range []struct {
		filter, refine *Tests
		want           bool
	}{{nil, nil, true}, {is(New, "x"), is(Old, "y"), true}, {is(New, "y"), nil, false}, {nil, is(Old, "x"), false}, {is(New, "x"), is(Old, "x"), false}} {
		if got := (Event{On: []string{Changed}, Filter: c.filter, Refine: c.refine}).Wants(Changed, r); got != c.want {
			t.Errorf("%+v is %v", c, got)
		}
	}
}

// An error goes to a log, so it says nothing of what is in the row.
func TestAValueThatCannotBeRead(t *testing.T) {
	for _, text := range []string{
		`{"secret": {"S": 5}}`, `{"secret": {"N": "secret"}}`, `{"secret": {"N": ""}}`, `{"secret": {"N": "1e99999"}}`, `{"secret": {"NS": ["1", "secret"]}}`, `{"secret": "secret"}`,
		`{"secret": {}}`, `{"secret": {"S": "a", "N": "1"}}`, `{"secret": {"secret": 1}}`, `{"secret": {"M": {"a": {"BOOL": "secret"}}}}`, `{"secret": {"L": [{"S": ["secret"]}]}}`,
	} {
		var row map[string]Value
		err := json.Unmarshal([]byte(text), &row)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestSettingsAreTheSameOnceReadBack(t *testing.T) {
	text := `{"partition_key":"PK","events":[{"event":"e","bus":"b","on":["added"],` +
		`"filter":{"new":{"a":{"fields":{"b":{"any":[{"equals":{"S":"x"}},{"not":[{"N":"1.5"}]},{"exists_simple":false}]}}}}},` +
		`"refine":{"changed":[["a","b"]],"old":{"c":{"any":[{"equals":{"BOOL":false}},{"above":"1","at_most":"2"}]}}},` +
		`"reshape":{"fields":{"f":{"fixed":{"S":""}},"g":{"items":[{"from":["new","a"]}]}}}}]}`
	var s Settings
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal([]byte(text), &a)
	_ = json.Unmarshal(got, &b)
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if string(x) != string(y) {
		t.Errorf("got  %s\nwant %s", y, x)
	}
}

func TestRead(t *testing.T) {
	record := func(id, at, value string) string {
		return `{"eventID": "` + id + `", "dynamodb": {"ApproximateCreationDateTime": ` + at + `, "NewImage": {"a": ` + value + `}}}`
	}
	for at, want := range map[string]string{"1678831218": "2023-03-14T22:00:18Z", "1678831218.0": "2023-03-14T22:00:18Z", "1.678831218E9": "2023-03-14T22:00:18Z", "1678831218.25": "2023-03-14T22:00:18.25Z"} {
		r, err := Read([]byte(record("x", at, `{"S": "b"}`)))
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := r.Time(); got != want {
			t.Errorf("%s is %s, want %s", at, got, want)
		}
	}
	for text, says := range map[string]string{
		record("x", "1", `{"S": 987}`): "type S", record("x", `"987"`, `987`): "a value is not", record("", "1", `{"S": "b"}`): "no id",
		record("x", "0", `{"S": "b"}`): "no time", `{"eventID": 987}`: "form that a stream has", `{"eventID": "x", "dynamodb": {}}`: "neither copy",
	} {
		_, err := Read([]byte(text))
		if err == nil || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "987") {
			t.Errorf("%s: %v, want %q", text, err, says)
		}
	}
}
