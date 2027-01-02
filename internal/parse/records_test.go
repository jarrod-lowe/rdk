package parse

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const aFunction = "kind: lambda\nname: notes\ndescription: d\ninput: { type: In }\noutput: { type: Out }\n"

func TestWhatADefinitionSaysOfItsLogAndItsTraces(t *testing.T) {
	d, err := Text("notes.yaml", []byte(aFunction+"connections:\n  $logs:\n    - log_policy: brief\n      "+strings.ReplaceAll(statement, ", ", "\n      ")+"\n  $traces: [ { trace_policy: never } ]\n  files: [ {} ]\n"))
	if err != nil {
		t.Fatal(err)
	}
	logs := &Recording{Policy: "brief", Place: schema.Place{Line: 7, Field: "connections.$logs[0].log_policy"},
		Stated: &schema.DataStatement{Class: "internal", Reason: "Only the IDs of threads", LoweredFrom: []string{"protected"}, Place: schema.Place{Line: 7, Field: "connections.$logs[0].data_classification"}}}
	traces := &Recording{Policy: "never", Place: schema.Place{Line: 12, Field: "connections.$traces[0].trace_policy"}}
	if !reflect.DeepEqual(d.Logs, logs) || !reflect.DeepEqual(d.Traces, traces) {
		t.Errorf("%+v, %+v", d.Logs, d.Traces)
	}
	if len(d.Connections) != 1 || d.Connections[0].Target != "files" {
		t.Errorf("%+v", d.Connections)
	}
	// A key of the project's own is a field of the connection, as it is of a store. It can be the only one there.
	for conns, want := range map[string]Recording{
		"{ log_policy: brief, encryption_key: notes-key }": {Policy: "brief", Key: "notes-key", Place: schema.Place{Line: 7, Field: "connections.$logs[0].log_policy"}},
		"{ encryption_key: notes-key }":                    {Key: "notes-key", Place: schema.Place{Line: 7, Field: "connections.$logs[0]"}},
	} {
		if d, err = Text("notes.yaml", []byte(aFunction+"connections:\n  $logs: [ "+conns+" ]\n")); err != nil || !reflect.DeepEqual(d.Logs, &want) {
			t.Errorf("%s: %v, %+v", conns, err, d.Logs)
		}
	}
	if d, err = Text("notes.yaml", []byte(aFunction)); err != nil || d.Logs != nil || d.Traces != nil {
		t.Errorf("%v, %+v", err, d)
	}
}

func TestMistakesInLogsAndTraces(t *testing.T) {
	const bucket = "kind: s3-bucket\nname: files\ndescription: d\n"
	for name, tc := range map[string]struct {
		text, conns, code, field, says, hint string
	}{
		"not a list":                     {aFunction, "$logs: { log_policy: brief }", diag.CodeBadConnections, "$logs", "a list with one mapping", "$logs: [ { log_policy: brief } ]"},
		"no entry":                       {aFunction, "$logs: []", diag.CodeConnectionEmpty, "$logs", "no entries", "default policy"},
		"two entries":                    {aFunction, "$traces: [ { trace_policy: a }, { trace_policy: b } ]", diag.CodeConnectionMultiple, "$traces", "2 entries", "$traces: [ { trace_policy: never } ]"},
		"an empty entry":                 {aFunction, "$traces: [ {} ]", diag.CodeMissingField, "$traces", "says nothing", "trace_policy"},
		"the other's field":              {aFunction, "$logs: [ { trace_policy: never } ]", diag.CodeUnknownField, "$logs[0].trace_policy", "unknown field", "log_policy, encryption_key, data_classification"},
		"not a name":                     {aFunction, "$logs: [ { log_policy: 7 } ]", "", "$logs[0].log_policy", "", ""},
		"a statement's field":            {aFunction, "$logs: [ { data_clasification: internal } ]", diag.CodeUnknownField, "$logs[0].data_clasification", "did you mean", ""},
		"a key that is no name":          {aFunction, "$logs: [ { encryption_key: 7 } ]", "", "$logs[0].encryption_key", "", ""},
		"a key for traces":               {aFunction, "$traces: [ { trace_policy: never, encryption_key: ours } ]", diag.CodeUnknownField, "$traces[0].encryption_key", "unknown field", ""},
		"a bucket":                       {bucket, "$logs: [ { log_policy: brief } ]", diag.CodeBadConnections, "$logs", `the kind "s3-bucket"`, "a lambda, an http-api, a scheduled-tests, a stepfunction of the type express, and a dynamodb-table that sends events"},
		"a bucket's traces":              {bucket, "$traces: [ { trace_policy: never } ]", diag.CodeBadConnections, "$traces", `the kind "s3-bucket"`, "only a lambda"},
		"tests before a deployment ends": {"kind: deploy-tests\nname: smoke\ndescription: d\n", "$logs: [ { log_policy: brief } ]", diag.CodeBadConnections, "$logs", `the kind "deploy-tests"`, "a scheduled-tests"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Text("x.yaml", []byte(tc.text+"connections:\n  "+tc.conns+"\n"))
			if err == nil {
				t.Fatal("it is accepted")
			}
			d := diagOf(t, err)
			if tc.code != "" && d.Code != tc.code || d.Field != "connections."+tc.field || !strings.Contains(d.Summary, tc.says) || !strings.Contains(d.Hint, tc.hint) || d.Hint == "" {
				t.Errorf("%+v", d.Diagnostic)
			}
		})
	}
}

// A message lists what has each of the two, so a kind that gets one is named there.
func TestWhatRecordsNamesEveryKind(t *testing.T) {
	var logs, traces []string
	for _, k := range kind.All() {
		r, ok := k.(kind.Recorder)
		if !ok {
			continue
		}
		logs = append(logs, k.Name()) // or some of its definitions, which the message says
		if r.Records(nil).Traces {
			traces = append(traces, k.Name())
		}
	}
	for what, kinds := range map[string][]string{schema.LogsName: logs, schema.TracesName: traces} {
		for _, k := range kind.All() {
			if named := slices.Contains(strings.Fields(strings.ReplaceAll(WhatRecords(what), ",", "")), k.Name()); named != slices.Contains(kinds, k.Name()) {
				t.Errorf("%s of %s: named is %v", what, k.Name(), named)
			}
		}
	}
}
