package schedule

import (
	"fmt"
	"io/fs"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func toFunction(name string) emit.Connected {
	return emit.Connected{Target: name, Kind: "lambda", Settings: map[string]any{}}
}

func toQueue(name string, message map[string]any) emit.Connected {
	return emit.Connected{Target: name, Kind: "queue", Settings: map[string]any{"message": message}}
}

func sweep(to ...emit.Connected) map[string]any {
	return New().WithConnections(map[string]any{"name": "daily-sweep", "description": "d", "time": "03:30", "time_zone": "Pacific/Auckland"}, to)
}

func TestEachTargetIsStartedByItself(t *testing.T) {
	attrs := sweep(toFunction("nightly"), toFunction("report"), toQueue("jobs", map[string]any{"task": "sweep", "due": "${due_at}"}))
	got, err := New().ModuleCall(attrs)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"description": "d", "expression": "cron(30 3 * * ? *)", "time_zone": "Pacific/Auckland",
		"function_arns": map[string]any{"nightly": "${module.nightly.function_arn}", "report": "${module.report.function_arn}"},
		"inputs": map[string]any{
			"nightly": `{"due_at":"<aws.scheduler.scheduled-time>","schedule":"daily-sweep"}`,
			"report":  `{"due_at":"<aws.scheduler.scheduled-time>","schedule":"daily-sweep"}`,
			"jobs":    `{"due":"<aws.scheduler.scheduled-time>","task":"sweep"}`,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v\nwant\n%v", got, want)
	}
	attrs["enabled"] = "${var.settings[\"x\"]}"
	if got, _ := New().ModuleCall(attrs); got["enabled"] != attrs["enabled"] {
		t.Errorf("%v", got)
	}
	calls := New().CallsFunctions(attrs)
	if len(calls) != 2 || calls[0].Function != "nightly" || calls[1].Function != "report" || calls[0].Method != "DailySweep" || !calls[0].Shared || !calls[0].NoCaller || calls[0].Field != "connections.nightly" {
		t.Errorf("%+v", calls)
	}
	if got, want := New().EntryNames(attrs), []string{"jobs", "nightly", "report"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

// A message that has what Terraform would read as an expression stays as it is.
func TestTheMessageIsText(t *testing.T) {
	got, err := New().ModuleCall(sweep(toQueue("jobs", map[string]any{
		"at": "it was ${due_at}, and ${due_at}", "share": "100%{x}", "html": "<b> & \"c\"", "n": uint64(3), "half": 0.5, "none": nil, "deep": map[string]any{"list": []any{"${due_at}", true}},
	})))
	if err != nil {
		t.Fatal(err)
	}
	const now = "<aws.scheduler.scheduled-time>"
	want := `{"at":"it was ` + now + `, and ` + now + `","deep":{"list":["` + now + `",true]},"half":0.5,"html":"<b> & \"c\"","n":3,"none":null,"share":"100%%{x}"}`
	if got := got["inputs"].(map[string]any)["jobs"]; got != want {
		t.Errorf("%v\nwant\n%v", got, want)
	}
}

func TestWhatAMessageCannotHave(t *testing.T) {
	for name, tt := range map[string]struct {
		message map[string]any
		says    string // nothing if it is fine
	}{
		"plain":                      {map[string]any{"task": "sweep"}, ""},
		"a dollar":                   {map[string]any{"price": "$5 {or so}"}, ""},
		"another placeholder":        {map[string]any{"a": "${now}"}, "${now}"},
		"one that has no end":        {map[string]any{"a": "${due_at"}, "${"},
		"with a space":               {map[string]any{"a": "${ due_at }"}, "${due_at}"},
		"deep":                       {map[string]any{"a": []any{map[string]any{"b": "x ${due_at} ${id}"}}}, "a[0].b"},
		"in a name":                  {map[string]any{"${due_at}": 1}, "name"},
		"a keyword of AWS's":         {map[string]any{"a": "<aws.scheduler.scheduled-time>"}, "${due_at}"},
		"another of them":            {map[string]any{"a": []any{"x <aws.scheduler.execution-id>"}}, "a[0]"},
		"one that AWS may add":       {map[string]any{"a": "<AWS.Scheduler.new"}, "aws.scheduler"},
		"one in a name":              {map[string]any{"a": map[string]any{"<aws.scheduler.attempt-number>": 1}}, "name"},
		"what JSON has no number of": {map[string]any{"a": math.Inf(1)}, "JSON"},
		"too long":                   {map[string]any{"a": strings.Repeat("x", 262144)}, "256"},
	} {
		fe := New().CheckLinks([]emit.Connected{toFunction("nightly"), toQueue("jobs", tt.message)})
		if tt.says == "" {
			if fe != nil {
				t.Errorf("%s: %+v", name, fe)
			}
			continue
		}
		if fe == nil {
			t.Errorf("%s: allowed", name)
			continue
		}
		if fe.Code != diag.CodeScheduleMessage || !strings.HasPrefix(fe.Field, "connections.jobs[0].message") || !strings.Contains(fe.Field+" "+fe.Summary+" "+fe.Hint, tt.says) {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

func TestAWarningForEachFunction(t *testing.T) {
	got := New().CheckReceived(sweep(toQueue("jobs", map[string]any{"a": 1}), toFunction("nightly"), toFunction("report")), nil, nil)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	want := schema.FieldError{Code: diag.CodeScheduleStartsFunction, Field: "connections.nightly",
		Summary: `"daily-sweep" starts the function "nightly" directly: a run that fails three times is lost`,
		Hint:    "to keep it, connect the schedule to a queue, and the queue to the function"}
	if got[0] != want || got[1].Field != "connections.report" || !diag.IsWarning(got[0].Code) {
		t.Errorf("%+v", got)
	}
	if got := New().CheckReceived(sweep(toQueue("jobs", map[string]any{"a": 1})), nil, nil); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

func TestTheModuleGetsTheQueuesARNs(t *testing.T) {
	render := func(actions ...string) offer.Rendered {
		r, err := offer.Policy("Allow", actions, []offer.Value{offer.RefTo("arn", "")}).Render(func(output, _ string) string { return "${module.jobs." + output + "}" })
		if err != nil {
			t.Fatal(err)
		}
		return r.WithSource("jobs")
	}
	got, err := New().ConnectionInputs([]offer.Rendered{render("sqs:SendMessage")})
	if want := map[string]any{"queue_arns": map[string]any{"jobs": "${module.jobs.arn}"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	got, err = New().ConnectionInputs([]offer.Rendered{render("sqs:SendMessage"), render("kms:Decrypt", "kms:GenerateDataKey")})
	if want := map[string]any{"queue_arns": map[string]any{"jobs": "${module.jobs.arn}"}, "queue_keys": map[string]any{"jobs": "${module.jobs.arn}"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	got, err = New().ConnectionInputs([]offer.Rendered{render("states:StartExecution")})
	if want := map[string]any{"queue_arns": map[string]any{}, "state_machine_arns": map[string]any{"jobs": "${module.jobs.arn}"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	if _, err := New().ConnectionInputs([]offer.Rendered{render("sqs:SendMessage", "sqs:ReceiveMessage")}); err == nil {
		t.Error("more than sending is taken")
	}
}

func TestNames(t *testing.T) {
	env := naming.Environment{Name: "dev", Type: "dev", Account: "111111111111", Region: "us-east-1"}
	needs, err := New().NameNeeds(sweep(toFunction("nightly"), toQueue("jobs", nil)), env)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]naming.Need{}
	for _, n := range needs {
		got[n.Input] = n
	}
	if len(got) != 5 {
		t.Errorf("%+v", got)
	}
	for input, most := range map[string]int{"name": 64, "role_name": 64, "errors_alarm_name": 255, naming.EntryInput("schedule_names", "nightly"): 64, naming.EntryInput("schedule_names", "jobs"): 64} {
		if n, ok := got[input]; !ok || n.Shape.MaxLength != most {
			t.Errorf("%s: %+v", input, n)
		}
	}
	// A schedule's name has to be the only one in its group, and a group is one definition's.
	other, _ := New().NameNeeds(map[string]any{"name": "other"}, env)
	if other[0].Namespace != needs[0].Namespace {
		t.Error("two groups could have one name")
	}
}

// rdk explains the default, and Terraform applies it.
func TestTheModuleHasTheSameDefault(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	_, block, _ := strings.Cut(string(b), "variable \"enabled\" {\n")
	block, _, _ = strings.Cut(block, "\n}\n")
	if want := fmt.Sprintf("default     = %t\n", defaultEnabled); !strings.Contains(block, want) {
		t.Errorf("want %q in\n%s", want, block)
	}
}
