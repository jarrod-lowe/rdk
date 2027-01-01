package eventbus

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
)

func TestModuleCall(t *testing.T) {
	in := map[string]any{"name": "events", "description": "d", "retention_policy": "short", "deletion_protection": false}
	got, err := New().ModuleCall(in)
	if want := map[string]any{"description": "d", "deletion_protection": false}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	if len(in) != 4 {
		t.Error("it changed the caller's map")
	}
	if got, err = New().ModuleCall(map[string]any{"name": "events", "description": "d"}); err != nil || !reflect.DeepEqual(got, map[string]any{"description": "d"}) {
		t.Errorf("with nothing given, the module has its own values: %v, %v", got, err)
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
	f, _ := New().Schema().Field(retentionField)
	if want := fmt.Sprintf("days = optional(number, %v)", f.Entry[0].RdkDefault); len(f.Entry) != 1 || f.Entry[0].Name != "days" || !strings.Contains(block("retention"), want) {
		t.Errorf("the module does not have %s", want)
	}
	f, _ = New().Schema().Field(protectionField)
	if f.RdkDefault != true || !regexp.MustCompile(`default +=\strue\n`).MatchString(block(protectionField)) {
		t.Error("a bus is not protected by default, in the module or in the schema")
	}
}

// The limits are EventBridge's: a year for the bus, and a day between the bus and a queue.
func TestTheLimitsOfThePolicy(t *testing.T) {
	s := New().Schema()
	retention, _ := s.Field(retentionField)
	if len(s.ConnectionFields) != 2 {
		t.Fatalf("%d fields of a connection", len(s.ConnectionFields))
	}
	// AWS keeps a change for a day, and an alarm of CloudWatch looks back over one at most.
	for _, f := range s.ConnectionFields[1].Entry {
		if strings.HasSuffix(f.Name, "_minutes") && (*f.Max != 1440 || strings.Contains(f.Description, "7 days")) {
			t.Errorf("%s: %d, %s", f.Name, *f.Max, f.Description)
		}
	}
	retry := s.ConnectionFields[0]
	if retry.EntryBlock() != "retry" || retry.EntriesBlock() != "retries" || len(retry.Entry) != 1 || retry.Entry[0].Name != "keep_trying_minutes" {
		t.Errorf("%+v", retry)
	}
	if d := retention.Entry[0]; *d.Min != 1 || *d.Max != 365 || d.RdkDefault != 14 {
		t.Errorf("%+v", d)
	}
	if d := retry.Entry[0]; *d.Min != 1 || *d.Max != 1440 || d.RdkDefault != 1440 {
		t.Errorf("%+v", d)
	}
	if _, has := s.Field(retry.Name); has {
		t.Error("a definition of a bus takes what only a connection to it can use")
	}
}

func TestNameNeeds(t *testing.T) {
	needs, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	want := []naming.Need{{Input: "name", Label: "event bus", Namespace: "aws/event-bus/123456789012/ap-southeast-2",
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 256}}}
	if err != nil || !reflect.DeepEqual(needs, want) || !reflect.DeepEqual(New().NameInputs(), []string{"name"}) {
		t.Errorf("%+v, %v", needs, err)
	}
	if _, err := New().NameNeeds(nil, naming.Environment{Name: "dev"}); err == nil {
		t.Error("want an error for an environment with no account (an rdk bug, not a user error)")
	}
}

func TestOutputs(t *testing.T) {
	if got := New().Outputs(nil); !reflect.DeepEqual(got, []string{"arn", "name"}) {
		t.Errorf("%v", got)
	}
}

func TestAConnectionIsLeaveToSendAndNothingElse(t *testing.T) {
	k := New()
	settings := map[string]any{"event": "placed", "on": []string{"added"}, "reshape": map[string]any{"a": 1}}
	if fe := k.CheckConnection("events", nil, settings, nil); fe != nil {
		t.Errorf("%+v", fe)
	}
	settings["filter"] = map[string]any{"new": map[string]any{"a": []any{map[string]any{"above": 1}}}}
	if fe := k.CheckConnection("events", nil, settings, nil); fe == nil || fe.Code != diag.CodeEventTestInRefine || fe.Field != "filter.new.a[0]" {
		t.Errorf("%+v", fe)
	}
	effects, err := k.Effects("events", nil, settings, nil, nil)
	if err != nil || len(effects) != 1 {
		t.Fatalf("%v, %v", effects, err)
	}
	r, err := effects[0].Render(func(output, _ string) string { return output })
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := r.Policy(); !ok || p.Effect != "Allow" || !reflect.DeepEqual(p.Actions, []string{"events:PutRawEvents"}) || !reflect.DeepEqual(p.Resources, []string{"arn"}) {
		t.Errorf("%+v", p)
	}
	if e := k.Edge(nil, settings); e.Valid() != nil || !strings.Contains(e.Description, "placed") {
		t.Errorf("%+v", e)
	}
}

// A queue gets no leave: EventBridge sends to it, with a role that the queue's own module makes.
func TestAQueuesConnectionGivesNothing(t *testing.T) {
	k := New()
	is := []offer.Capability{offer.GetsEvents}
	settings := map[string]any{"events": []string{"placed", "gone"}, "filter": map[string]any{"total": []any{map[string]any{"above": 200}}}}
	if fe := k.CheckConnection("events", nil, settings, is); fe != nil {
		t.Errorf("%+v", fe)
	}
	if effects, err := k.Effects("events", nil, settings, nil, is); err != nil || len(effects) > 0 {
		t.Errorf("%v, %v", effects, err)
	}
	if e := k.Edge(nil, settings); e.Valid() != nil || e.Data != offer.DataToConsumer || !strings.Contains(e.Description, "placed, gone") {
		t.Errorf("%+v", e)
	}
	settings["filter"] = map[string]any{"total": []any{map[string]any{"matches": "a*"}}}
	if fe := k.CheckConnection("events", nil, settings, is); fe == nil || fe.Field != "filter.total[0]" {
		t.Errorf("%+v", fe)
	}
	// The one policy has the limits of both, and each sees its own.
	all := map[string]bool{}
	for _, f := range append(SenderAlarms().Entry, ListenerAlarms().Entry...) {
		if all[f.Name] {
			t.Errorf("%s is for tables and for queues", f.Name)
		}
		all[f.Name] = true
	}
	for _, f := range AlarmPolicy().Entry {
		delete(all, f.Name)
	}
	if len(all) > 0 || len(AlarmPolicy().Entry) != 6 {
		t.Errorf("the policy does not have %v", all)
	}
}

// A step function can do both, and only to send does it get leave, and the bus's ARN for its steps.
func TestAStepFunctionsConnection(t *testing.T) {
	k, is := New(), []offer.Capability{offer.Principal, offer.GetsEvents, offer.WritesEvents}
	heard, sent := map[string]any{"events": []string{"placed"}}, map[string]any{"event": "closed"}
	for _, settings := range []map[string]any{heard, sent} {
		if fe := k.CheckConnection("events", nil, settings, is); fe != nil {
			t.Errorf("%+v", fe)
		}
	}
	if fe := k.CheckConnection("events", nil, map[string]any{}, is); fe == nil || fe.Code != diag.CodeEventEntryUnclear {
		t.Errorf("%+v", fe)
	}
	if effects, err := k.Effects("events", nil, heard, nil, is); err != nil || len(effects) > 0 {
		t.Errorf("%v, %v", effects, err)
	}
	effects, err := k.Effects("events", nil, sent, nil, is)
	if err != nil || len(effects) != 2 {
		t.Fatalf("%v, %v", effects, err)
	}
	policy, _ := effects[0].Policy()
	pair, _ := effects[1].Pair()
	if !reflect.DeepEqual(policy.Actions, SendActions()) || pair.Key != ValueARN {
		t.Errorf("%+v, %+v", policy, pair)
	}
	if e := k.Edge(nil, sent); e.Valid() != nil || e.Data != offer.DataToTarget || e.Carries != offer.CarriesData {
		t.Errorf("%+v", e)
	}
	if first := k.Offers()[0]; len(first.Settings) != 5 || first.Settings[0].Name != "event" || first.Settings[1].Required {
		t.Errorf("%+v", first.Settings)
	}
}
