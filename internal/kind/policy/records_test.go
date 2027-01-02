package policy

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func TestAPolicyForLogsOrTracesHasToSaySomething(t *testing.T) {
	type m = map[string]any
	for name, tt := range map[string]struct {
		kind  RecordsKind
		attrs m
		field string // that is wrong, or empty
	}{
		"nothing":                    {NewLogs(), m{"defaults": m{}}, "logs"},
		"nothing about traces":       {NewTraces(), m{}, "traces"},
		"no entries":                 {NewLogs(), m{"logs": m{}}, "logs"},
		"an entry with no setting":   {NewLogs(), m{"logs": m{"brief": m{}}}, "logs.brief"},
		"a setting with no value":    {NewTraces(), m{"traces": m{"never": m{"record": m{}}}}, "traces.never.record"},
		"a default with no value":    {NewLogs(), m{"defaults": m{"log": m{}}}, "defaults.log"},
		"an entry":                   {NewLogs(), m{"logs": m{"brief": m{"keep_days": m{"default": 7}}}}, ""},
		"a default, for one that is": {NewTraces(), m{"defaults": m{"trace": m{"default": "never"}}}, ""},
	} {
		fe := tt.kind.Schema().Validate(tt.attrs)
		if tt.field == "" && fe != nil || tt.field != "" && (fe == nil || fe.Code != diag.CodeMissingField || fe.Field != tt.field || fe.Hint == "") {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

// The old setting goes to one place, and the error has the file to write.
func TestWhereLogRetentionDaysWent(t *testing.T) {
	type m = map[string]any
	const file = "kind: policy/logs\n  name: our-logs\n  description: How long logs are kept\n  logs:\n"
	for name, tt := range map[string]struct {
		got  []schema.FieldError
		want []string
	}{
		"not there": {MovedLogDays(m{"memory_mb": 1}), nil},
		"in a definition": {MovedLogDays(m{"log_retention_days": 14}),
			[]string{"connections:\n    $logs:\n      - log_policy: for-14-days\n", file + "    for-14-days: { keep_days: { default: 14 } }"}},
		"not a number": {MovedLogDays(m{"log_retention_days": "x"}), []string{"log_policy: other\n", "other: { keep_days: { default: <days> } }"}},
		"in a policy": {movedLogDefault(m{"defaults": m{"log_retention_days": m{"default": 7, "prod": 365}}}),
			[]string{file + "    normal: { keep_days: { default: 7, prod: 365 } }\n  defaults:\n    log: { default: normal }"}},
		"for one type":  {movedLogDefault(m{"defaults": m{"log_retention_days": m{"prod": 365}}}), []string{"{ default: 30, prod: 365 }"}},
		"for each type": {movedLogDefault(m{"defaults": m{"log_retention_days": m{"dev": 1, "stage": 3, "prod": 365}}}), []string{"{ dev: 1, stage: 3, prod: 365 }"}},
	} {
		if len(tt.want) == 0 {
			if len(tt.got) > 0 {
				t.Errorf("%s: %+v", name, tt.got)
			}
			continue
		}
		if len(tt.got) != 1 || tt.got[0].Code != diag.CodeFieldMoved {
			t.Errorf("%s: %+v", name, tt.got)
			continue
		}
		for _, want := range tt.want {
			if !strings.Contains(tt.got[0].Hint, want) {
				t.Errorf("%s: no %q in\n%s", name, want, tt.got[0].Hint)
			}
		}
	}
	for name, has := range map[string]bool{"lambda": true, "http-api": true, "queue": false} {
		k := New(Prefix+name, schema.Kind{Name: name, Fields: []schema.Field{{Name: "a", Type: schema.IntType, RdkDefault: 1, Example: "1"}}})
		if moved := k.Schema().Moved; (moved != nil) != has {
			t.Errorf("%s: %v", name, moved != nil)
		}
	}
}
