package queue

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/queue/queueruntime"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func handled(more map[string]any) map[string]any {
	settings := map[string]any{"message": schema.TypeRef{Type: "IndexJob"}}
	attrs := map[string]any{"name": "index-mail", "description": "d"}
	for k, v := range more {
		if _, own := New().Schema().Field(k); own {
			attrs[k] = v
		} else {
			settings[k] = v
		}
	}
	return New().WithConnections(attrs, []emit.Connected{{Target: "worker", Kind: "lambda", Settings: settings}})
}

// callField is a setting of the connection to the function.
func callField(t *testing.T, name string) schema.Field {
	t.Helper()
	for _, f := range New().Schema().CallFields {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("no %s", name)
	return schema.Field{}
}

func TestValidate(t *testing.T) {
	senders := func(s ...map[string]any) map[string]any { return map[string]any{"senders": s} }
	for _, ok := range []map[string]any{
		{"name": "a", "description": "d"}, handled(nil),
		senders(map[string]any{"rule": "r"}, map[string]any{"rule": "r", "bus": "b"}, map[string]any{"role": "r"}),
	} {
		if fe := validate(ok); fe != nil {
			t.Errorf("%v: %+v", ok, fe)
		}
	}
	for name, tt := range map[string]struct {
		attrs             map[string]any
		code, field, hint string
	}{
		"a rule and role":  {senders(map[string]any{"rule": "r"}, map[string]any{"rule": "r", "role": "r"}), diag.CodeQueueSender, "senders[1]", "two senders"},
		"only a bus":       {senders(map[string]any{"bus": "b"}), diag.CodeQueueSender, "senders[0]", "the rule's name"},
		"a bus and a role": {senders(map[string]any{"bus": "b", "role": "r"}), diag.CodeQueueSender, "senders[0]", "the rule's name"},
		"nothing":          {senders(map[string]any{}), diag.CodeQueueSender, "senders[0]", "a rule or a role"},
	} {
		if fe := validate(tt.attrs); fe == nil || fe.Code != tt.code || fe.Field != tt.field || fe.Hint == "" || !strings.Contains(fe.Hint, tt.hint) {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

func TestTheNamesOfSenders(t *testing.T) {
	f, _ := New().Schema().Field(sendersField)
	for _, tt := range []struct {
		field   string
		ok, bad []string
	}{
		{"rule", []string{"a", "mail.arrived-1_x", strings.Repeat("a", 64)}, []string{"", "a/b", "a b", "*", "arn:aws:events:x", strings.Repeat("a", 65), "a\n"}},
		{"bus", []string{"default", "aws.partner/example.com/1"}, []string{"", "/a", "a*", "a:b", "a\n"}},
		{"role", []string{"mailer", "services/mailer", "a/b/c+=,.@_-"}, []string{"", "/a", "a/", "*", "a*b", "arn:aws:iam::1:role/x", "a b", "a//b*", "a\n"}},
	} {
		for _, field := range f.Item.Fields {
			if field.Name != tt.field {
				continue
			}
			pattern := regexp.MustCompile(field.Pattern)
			for _, v := range tt.ok {
				if !pattern.MatchString(v) {
					t.Errorf("%s: %q is refused", tt.field, v)
				}
			}
			for _, v := range tt.bad {
				if pattern.MatchString(v) {
					t.Errorf("%s: %q is taken", tt.field, v)
				}
			}
		}
	}
}

func TestModuleCall(t *testing.T) {
	got, err := New().ModuleCall(map[string]any{"name": "index", "description": "d"})
	if want := map[string]any{"description": "d"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	got, err = New().ModuleCall(handled(map[string]any{"max_concurrent": 3, "messages_per_call": 2, "deletion_protection": false, "retry_policy": "patient"}))
	want := map[string]any{"description": "d", "max_concurrent": 3, "messages_per_call": 2, "deletion_protection": false,
		"function_arn": "${module.worker.function_arn}", "function_role_name": "${module.worker.role_name}", "function_timeout_seconds": "${module.worker.timeout_seconds}"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	if _, err := New().ModuleCall(map[string]any{"senders": []map[string]any{{"rule": "r"}}}); err == nil {
		t.Error("want an error for senders that internal/settings has not seen (an rdk bug, not a user error)")
	}
}

// rdk's own values are in the module and in the schema, which rdk explain and the README go
// by. They must be the same.
func TestTheModuleHasRdksOwnValues(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	block := func(variable string) string {
		_, rest, ok := strings.Cut(string(b), `variable "`+variable+`" {`)
		if !ok {
			t.Fatalf("the module has no %s", variable)
		}
		rest, _, _ = strings.Cut(rest, "\n}")
		return rest
	}
	f := callField(t, retryField)
	if want := "optional(list(number), " + schema.ValueText(f.Entry[0].RdkDefault) + ")"; len(f.Entry) != 1 || !strings.Contains(block("retry"), want) {
		t.Errorf("the module does not have %s", want)
	}
	delay, _ := New().Schema().Field(delayField)
	if want := "optional(number, " + schema.ValueText(delay.Entry[0].RdkDefault) + ")"; len(delay.Entry) != 1 || !strings.Contains(block("delay"), want) {
		t.Errorf("the module does not have %s", want)
	}
	for _, name := range []string{concurrentField, perCallField, protectionField} {
		f, own := New().Schema().Field(name)
		if !own {
			f = callField(t, name)
		}
		if !regexp.MustCompile(`default +=\s` + fmt.Sprint(f.RdkDefault) + "\n").MatchString(block(name)) {
			t.Errorf("%s is not %v in the module", name, f.RdkDefault)
		}
	}
	if schema.CallersVariable != queue.CallersVariable {
		t.Error("the function is told of its queues in one variable, and looks in another")
	}
}

// All the waits together end before SQS deletes the message.
func TestTheWaitsEndInTime(t *testing.T) {
	// Every try can run for as long as a function may, and a crash or a timeout makes the message
	// wait for six times that. At least 12 hours are left for the time before the first try.
	const fourteenDays, longestRun, spare = 14 * 24 * 60 * 60, 900, 12 * 60 * 60
	longest := maxWaits*(longestRun+max(maxWaitSeconds, 6*longestRun)) + longestRun
	if longest+spare > fourteenDays {
		t.Errorf("a message's tries can take %d seconds, and SQS keeps it for %d", longest, fourteenDays)
	}
}

func TestNameNeeds(t *testing.T) {
	for later, attrs := range map[string]map[string]any{
		"":                                      handled(nil),
		" (only made once there is a function)": {"name": "a"},
	} {
		got, err := New().NameNeeds(attrs, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
		if err != nil {
			t.Fatal(err)
		}
		queues := naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 80}
		alarms := naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 255}
		const queue, alarm = "aws/sqs-queue/123456789012/ap-southeast-2", "aws/cloudwatch-alarm/123456789012/ap-southeast-2"
		want := []naming.Need{
			{Input: "name", Label: "queue", Namespace: queue, Shape: queues},
			{Input: "set_aside_name", Label: "set-aside queue" + later, Namespace: queue, Shape: queues, Qualifier: "set-aside"},
			{Input: "set_aside_alarm_name", Label: "alarm for set-aside messages" + later, Namespace: alarm, Shape: alarms, Qualifier: "set-aside"},
			{Input: "waiting_alarm_name", Label: "alarm for messages that wait" + later, Namespace: alarm, Shape: alarms, Qualifier: "waiting"},
			{Input: "stopped_alarm_name", Label: "alarm for a stopped queue" + later, Namespace: alarm, Shape: alarms, Qualifier: "stopped"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%+v", got)
		}
		var inputs []string
		for _, n := range got {
			inputs = append(inputs, n.Input)
		}
		slices.Sort(inputs)
		if !slices.Equal(inputs, New().NameInputs()) {
			t.Errorf("%v and %v", inputs, New().NameInputs())
		}
		if New().MakesAlarms(attrs) != (later == "") {
			t.Errorf("%v: the wrong answer to whether it has alarms", attrs)
		}
	}
}

func TestEffects(t *testing.T) {
	settings := map[string]any{"profile": "send"}
	for name, tt := range map[string]struct {
		names []string
		want  offer.Length
	}{
		"known":   {[]string{"demo-dev-a", "demo-stage-a"}, offer.Between(len("https://sqs.us-east-1.amazonaws.com/123456789012/")+10, len("https://sqs..amazonaws.com.cn/123456789012/")+naming.MaxRegionLength+12)},
		"unknown": {[]string{"demo-dev-a", ""}, offer.AtLeast(len("https://sqs.us-east-1.amazonaws.com/123456789012/") + 1)},
	} {
		got, err := New().Effects("a", nil, settings, tt.names, []offer.Capability{offer.Principal, offer.KeyValue})
		if err != nil || len(got) != 2 {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
		p, _ := got[0].Policy()
		if want := (offer.IdentityPolicy{Effect: "Allow", Actions: []string{"sqs:SendMessage"}, Resources: []offer.Value{offer.RefTo("arn", "")}}); !reflect.DeepEqual(p, want) {
			t.Errorf("%s: %+v", name, p)
		}
		if kv, _ := got[1].Pair(); kv.Key != "queue_url" || kv.ValueLength != tt.want {
			t.Errorf("%s: %+v, want %+v", name, kv, tt.want)
		}
	}
	if got, err := New().Effects("a", nil, settings, nil, []offer.Capability{offer.Principal}); err != nil || len(got) != 1 {
		t.Errorf("%+v, %v", got, err)
	}
	if _, err := New().Effects("a", nil, map[string]any{"profile": "receive"}, nil, nil); err == nil {
		t.Error("want an error for a profile outside the choices (an rdk bug, not a user error)")
	}
	if e := New().Edge(nil, settings); e.Valid() != nil || e.Data != offer.DataToTarget {
		t.Errorf("%+v", e)
	}
}

func TestCallsFunctions(t *testing.T) {
	if got := New().CallsFunctions(map[string]any{"name": "a"}); len(got) != 0 {
		t.Errorf("a queue without a function calls %+v", got)
	}
	got := New().CallsFunctions(handled(nil))
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	if u := got[0]; u.Function != "worker" || !u.Shared || u.Message.Type != "IndexJob" || u.Method != "IndexMail" || u.Field != "connections.worker" || u.MessageField != "connections.worker[0].message" || u.Tells != "for_function" || u.MaxTimeoutSeconds != 0 {
		t.Errorf("%+v", u)
	}
}

// The function is told of a queue once, so several schemas don't make that longer.
func TestSeveralSchemasTellTheFunctionOnce(t *testing.T) {
	bytes := func(names ...string) int {
		total := 0
		for _, u := range New().CallsFunctions(handled(map[string]any{schema.SchemasField: names})) {
			total += u.TellsBytes
		}
		return total
	}
	if one, three := bytes("a"), bytes("a", "b", "c"); one == 0 || one != three {
		t.Errorf("one schema takes %d bytes, and three take %d", one, three)
	}
}

// A schedule sends one message that its definition has, so that is all there is to say. Anything else that
// sends has code of its own for it.
func TestTheOfferToASchedule(t *testing.T) {
	schedule := []offer.Capability{offer.CallsFunctions, offer.Principal, offer.SendsMessage}
	o := New().Offers()[0]
	if err := o.Validate(); err != nil {
		t.Error(err)
	}
	if len(o.Settings) != 2 || o.Settings[1].Name != "schemas" || o.Settings[1].MaxItems != 1 || o.Settings[0].Name != "message" || !o.Settings[0].Required || o.Settings[0].Type != schema.FreeType {
		t.Errorf("%+v", o.Settings)
	}
	if !slices.Contains(o.Requires, offer.SendsMessage) {
		t.Error("it is for others too")
	}
	if all := New().Offers(); len(all) != 3 || !reflect.DeepEqual(all[2], New().Offer()) || all[2].Settings[0].Name != "profile" || all[2].Settings[1].Name != "schemas" ||
		len(all[1].Settings) != 1 || !slices.Contains(all[1].Requires, offer.CallsFunctions) {
		t.Errorf("%+v", all)
	}
	settings := map[string]any{"message": map[string]any{"task": "sweep"}}
	got, err := New().Effects("jobs", nil, settings, []string{"acme-dev-jobs"}, schedule)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	r, err := got[0].Render(func(output, _ string) string { return output })
	if p, ok := r.Policy(); err != nil || !ok || !reflect.DeepEqual(p.Actions, []string{"sqs:SendMessage"}) || !reflect.DeepEqual(p.Resources, []string{"arn"}) {
		t.Errorf("%+v, %v", r, err)
	}
	if e := New().Edge(nil, settings); e.Type != "send" || e.Valid() != nil {
		t.Errorf("%+v", e)
	}
}
