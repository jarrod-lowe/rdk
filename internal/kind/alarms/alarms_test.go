package alarms

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// entry is an alarm on a count, with some of it changed. A nil takes a field away.
func entry(more map[string]any) map[string]any {
	out := map[string]any{"description": "Many refused sign-ins.", "function": "api", "message": "sign-in refused", "count_over": 50, "within": "hour"}
	maps.Copy(out, more)
	maps.DeleteFunc(out, func(_ string, v any) bool { return v == nil })
	return out
}

func with(entries map[string]any) map[string]any {
	return map[string]any{"name": "spending", "description": "d", "logs": entries}
}

func TestValidate(t *testing.T) {
	highest := func(v any) map[string]any {
		return entry(map[string]any{"count_over": nil, "field": "cost_usd", "highest_over": v})
	}
	for name, ok := range map[string]map[string]any{
		"a count": entry(nil), "none at all": entry(map[string]any{"count_over": 0}),
		"a count by type": entry(map[string]any{"count_over": schema.ByType{"default": 5, "prod": "20"}}),
		"a total":         entry(map[string]any{"count_over": nil, "field": "a.b", "total_over": 5}),
		"a highest":       highest(5), "a fraction": highest("2.5"), "a fraction by type": highest(schema.ByType{"default": 5, "prod": "20.25"}),
	} {
		if fe := validate(with(map[string]any{"x": ok})); fe != nil {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	for name, tt := range map[string]struct {
		entry             map[string]any
		code, field, says string
	}{
		"no limit":             {entry(map[string]any{"count_over": nil}), diag.CodeAlarmLimit, "logs.x", "does not say when"},
		"two limits":           {entry(map[string]any{"field": "a", "highest_over": 5}), diag.CodeAlarmLimit, "logs.x", "count_over and highest_over"},
		"a count of a field":   {entry(map[string]any{"field": "a"}), diag.CodeAlarmLimit, "logs.x.field", "counts lines"},
		"a total of nothing":   {entry(map[string]any{"count_over": nil, "total_over": 5}), diag.CodeAlarmLimit, "logs.x", "does not say of what"},
		"half a line":          {entry(map[string]any{"count_over": "0.5"}), diag.CodeFieldBadFormat, "logs.x.count_over", "a whole number"},
		"less than none":       {entry(map[string]any{"count_over": -1}), diag.CodeFieldBadFormat, "logs.x.count_over", `"-1"`},
		"yes":                  {highest(true), diag.CodeFieldBadFormat, "logs.x.highest_over", `"true"`},
		"no number, by type":   {highest(schema.ByType{"default": 5, "prod": "many"}), diag.CodeFieldBadFormat, "logs.x.highest_over.prod", `"many"`},
		"not as AWS writes it": {highest("1e3"), diag.CodeFieldBadFormat, "logs.x.highest_over", `"1e3"`},
	} {
		if fe := validate(with(map[string]any{"a": entry(nil), "x": tt.entry})); fe == nil || fe.Code != tt.code || fe.Field != tt.field || fe.Hint == "" || !strings.Contains(fe.Summary, tt.says) {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	if fe := validate(with(map[string]any{})); fe == nil || fe.Code != diag.CodeEmptyField || fe.Field != "logs" {
		t.Errorf("%+v", fe)
	}
}

// Neither can end the text of a filter pattern, or have a meaning in one.
func TestNothingCanBreakOutOfThePattern(t *testing.T) {
	message, field := regexp.MustCompile(messagePattern), regexp.MustCompile(fieldPattern)
	for _, ok := range []string{"a", "sign-in refused", "it's 5 o'clock: (really)?", "a  b", "GET /threads/1 = 404", "a@b.c, #1_2+3; !"} {
		if !message.MatchString(ok) {
			t.Errorf("the message %q is refused", ok)
		}
	}
	for _, bad := range []string{"", " a", "a ", " ", `a"b`, `a\`, "a*", "%a%", "$.x", "{a}", "a|b", "a&&b", "a<b", "a>b", "a[0]", "a\nb", "a\n", "a\tb", "größer", "a`b", "${x}", "a^b", "~"} {
		if message.MatchString(bad) {
			t.Errorf("the message %q is taken", bad)
		}
	}
	for _, ok := range []string{"a", "cost_usd", "use.input-tokens", "_x9"} {
		if !field.MatchString(ok) {
			t.Errorf("the field %q is refused", ok)
		}
	}
	for _, bad := range []string{"", ".", "a.", ".a", "a..b", "$.a", "a b", "a*", "9a", "a[0]", `a"`, "a}", "a\n", "a=1"} {
		if field.MatchString(bad) {
			t.Errorf("the field %q is taken", bad)
		}
	}
}

// AWS takes 1024 characters for the text of an alarm.
func TestTheLongestTextFits(t *testing.T) {
	const function, words = 32, len(`. The highest  in "", which the function  logs, was more than 999999999999.999999 in the last 60 minutes. See the function's log.`)
	if n := maxDescription + maxMessage + maxField + function + words; n > 1024 {
		t.Errorf("it can have %d characters", n)
	}
}

func TestModuleCall(t *testing.T) {
	attrs := with(map[string]any{"refused": entry(map[string]any{"count_over": "${a reference}"})})
	got, err := New().ModuleCall(attrs)
	want := map[string]any{"environment": "${var.environment.name}", "logs": map[string]any{"refused": map[string]any{
		"description": "Many refused sign-ins.", "function": "api", "log_group_name": "${module.api.log_group_name}", "message": "sign-in refused",
		"count_over": "${a reference}", "within": "hour"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	if !reflect.DeepEqual(attrs["logs"].(map[string]any)["refused"], entry(map[string]any{"count_over": "${a reference}"})) {
		t.Error("the definition has changed")
	}
	if _, err := New().ModuleCall(with(map[string]any{"x": entry(map[string]any{"count_over": schema.ByType{"dev": 1}})})); err == nil {
		t.Error("want an error for a limit that internal/settings has not seen (an rdk bug, not a user error)")
	}
}

func TestNamesAndReferences(t *testing.T) {
	attrs := with(map[string]any{"b": entry(nil), "a-1": entry(map[string]any{"function": "enrich"})})
	needs, err := New().NameNeeds(attrs, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil || len(needs) != 2 {
		t.Fatalf("%+v, %v", needs, err)
	}
	for i, entry := range []string{"a-1", "b"} {
		want := naming.Need{Input: "alarm_names/" + entry, Label: "alarm " + entry, Qualifier: entry, Namespace: "aws/cloudwatch-alarm/123456789012/ap-southeast-2",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 255}}
		if !reflect.DeepEqual(needs[i], want) {
			t.Errorf("%+v", needs[i])
		}
	}
	if got := New().EntryNames(attrs); !slices.Equal(got, []string{"a-1", "b"}) {
		t.Error(got)
	}
	want := []offer.Reference{
		{Field: "logs.a-1.function", Resource: "enrich", Output: "log_group_name", Kind: "lambda", Purpose: "to watch the log for a-1", Carries: offer.CarriesNoData},
		{Field: "logs.b.function", Resource: "api", Output: "log_group_name", Kind: "lambda", Purpose: "to watch the log for b", Carries: offer.CarriesNoData},
	}
	if got := New().References(attrs); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	if _, err := New().NameNeeds(attrs, naming.Environment{Name: "x"}); err == nil {
		t.Error("want an error without an account")
	}
}

func TestTheReadmesPart(t *testing.T) {
	got := New().CatalogueItem(with(map[string]any{
		"a": entry(map[string]any{"count_over": schema.ByType{"default": 50, "prod": 200}}),
		"b": entry(map[string]any{"count_over": nil, "field": "cost_usd", "highest_over": schema.ByType{"default": "2.5"}, "within": "day"}),
		"c": entry(map[string]any{"count_over": nil, "field": "tokens", "total_over": 9}),
	}))
	want := []string{
		`Many refused sign-ins. It goes off when the function api logs "sign-in refused" more than 200 (prod) or 50 (elsewhere) times, in the last hour.`,
		`Many refused sign-ins. It goes off when cost_usd in a line "sign-in refused" of the function api is more than 2.5, in the last day.`,
		`Many refused sign-ins. It goes off when tokens in all the lines "sign-in refused" of the function api adds up to more than 9, in the last hour.`,
	}
	for i, f := range got {
		if f.Value != want[i] || f.Name != fmt.Sprintf("%c", 'a'+i) {
			t.Errorf("%+v", f)
		}
	}
}
