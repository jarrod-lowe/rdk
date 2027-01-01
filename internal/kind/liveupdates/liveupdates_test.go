package liveupdates

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	live "github.com/jarrod-lowe/rdk/internal/kind/liveupdates/liveruntime"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

type m = map[string]any

func aChannel(message string, values ...string) m {
	return m{"description": "d", "values": values, "message": schema.TypeRef{Type: message}}
}

func definition(channels m) m {
	return m{"name": "live", "description": "d", "user_pool": "people", "scope": "api", "function": "may-listen", "channels": channels}
}

func TestValidate(t *testing.T) {
	for _, ok := range []m{
		{"changes": aChannel("Changes", "account")},
		{"changes": aChannel("Changes", "account", "folder-id", "type"), "progress": aChannel("Changes", "account"), strings.Repeat("a", 50): aChannel("Other", "a")},
	} {
		if fe := validate(definition(ok)); fe != nil {
			t.Errorf("%v: %+v", ok, fe)
		}
	}
	for name, tt := range map[string]struct {
		channels    m
		code, field string
	}{
		"no channel":                   {m{}, diag.CodeEmptyField, "channels"},
		"a long name":                  {m{strings.Repeat("a", 51): aChannel("Changes", "a")}, diag.CodeLiveUpdatesChannel, "channels." + strings.Repeat("a", 51)},
		"a type of rdk's":              {m{"changes": aChannel("New", "a")}, diag.CodeBadTypeRef, "channels.changes.message"},
		"the client's type":            {m{"changes": aChannel("Client", "a")}, diag.CodeBadTypeRef, "channels.changes.message"},
		"two channels with one method": {m{"mail-1": aChannel("A", "a"), "mail1": aChannel("A", "a")}, diag.CodeLiveUpdatesChannel, "channels.mail1"},
		"two types in one file":        {m{"a": aChannel("MailAPI", "a"), "b": aChannel("MailApi", "a")}, diag.CodeBadTypeRef, "channels.b.message"},
		"two values with one field":    {m{"changes": aChannel("Changes", "id-1", "id1")}, diag.CodeLiveUpdatesChannel, "channels.changes.values"},
		"two with one parameter":       {m{"changes": aChannel("Changes", "message", "message-value")}, diag.CodeLiveUpdatesChannel, "channels.changes.values"},
	} {
		fe := validate(definition(tt.channels))
		if fe == nil || fe.Code != tt.code || fe.Field != tt.field || fe.Hint == "" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	for name, ok := range map[string]bool{"live": true, "live-updates": true, "main": false, "ran-ge": false, "type": false} {
		attrs := definition(m{"changes": aChannel("Changes", "a")})
		attrs["name"] = name
		if fe := validate(attrs); (fe == nil) != ok || fe != nil && fe.Code != diag.CodeLiveUpdatesName {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

func TestModuleCall(t *testing.T) {
	attrs := definition(m{"changes": aChannel("Changes", "a")})
	got, err := New().ModuleCall(attrs)
	want := m{"description": "d", "pool_id": "${module.people.pool_id}", "issuer": "${module.people.issuer}", "scope": `${module.people.scopes["api"]}`, "function_arn": "${module.may-listen.function_arn}"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	for _, field := range []string{"user_pool", "scope", "function"} {
		without := definition(nil)
		delete(without, field)
		if _, err := New().ModuleCall(without); err == nil {
			t.Errorf("there is a module without %s, and so without the check", field)
		}
	}
}

func TestNameNeeds(t *testing.T) {
	got, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil {
		t.Fatal(err)
	}
	want := []naming.Need{
		{Input: "name", Label: "API and channel namespace", Namespace: "aws/appsync-api/123456789012/ap-southeast-2", Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 50}},
		{Input: "role_name", Label: "role that calls the function", Namespace: "aws/iam-role/123456789012", Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}},
		{Input: "errors_alarm_name", Label: "alarm for errors", Namespace: "aws/cloudwatch-alarm/123456789012/ap-southeast-2", Qualifier: "errors", Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 255}},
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
}

func TestEffects(t *testing.T) {
	both := []offer.Capability{offer.Principal, offer.KeyValue}
	for profile, documents := range map[string]int{"send": 1, "address": 0} {
		got, err := New().Effects("live", nil, m{"profile": profile}, []string{"demo-dev-live", "demo-stage-live"}, both)
		if err != nil || len(got) != documents+3 {
			t.Fatalf("%s: %+v, %v", profile, got, err)
		}
		if documents == 1 {
			d, ok := got[0].Document()
			// The limits of a function cannot narrow it, so they let it through.
			if !ok || d.Output != "policy" || !slices.Equal(d.Actions, []string{"appsync:EventPublish"}) || !d.InLimits {
				t.Errorf("%+v", d)
			}
		}
		var keys []string
		for _, e := range got[documents:] {
			kv, _ := e.Pair()
			keys = append(keys, kv.Key)
			if n := kv.ValueLength; kv.Key == "channels" && n != offer.Between(14, 16) {
				t.Errorf("the channels start with %+v", n)
			}
		}
		if !slices.Equal(keys, []string{"url", "host", "channels"}) {
			t.Errorf("%s gives %v", profile, keys)
		}
		if e := New().Edge(nil, m{"profile": profile}); e.Valid() != nil || (e.Data == offer.DataToTarget) != (profile == "send") {
			t.Errorf("%s: %+v", profile, e)
		}
	}
	if _, err := New().Effects("live", nil, m{"profile": "listen"}, nil, both); err == nil {
		t.Error("want an error for a profile outside the choices (an rdk bug, not a user error)")
	}
}

func TestWhatItNeedsOfOthers(t *testing.T) {
	attrs := definition(m{"changes": aChannel("Changes", "a")})
	uses := New().CallsFunctions(attrs)
	if len(uses) != 1 {
		t.Fatalf("%+v", uses)
	}
	if u := uses[0]; u.Function != "may-listen" || u.Shared || !u.Message.IsZero() || u.Tells != "for_function" || !slices.Equal(u.LimitsFrom, []string{"token"}) || u.Package != "channels/may-listen" {
		t.Errorf("%+v", u)
	}
	if got, want := New().TokensOf(attrs), (schema.TokenUse{Pool: "people", Scope: "api", PoolField: "user_pool", ScopeField: "scope"}); len(got) != 1 || got[0] != want {
		t.Errorf("%+v", got)
	}
	if schema.CallersVariable != live.CallersVariable {
		t.Error("the function is told of the live updates in one variable, and looks in another")
	}
}

func TestParameter(t *testing.T) {
	for value, want := range map[string]string{"account": "account", "folder-id": "folderId", "type": "typeValue", "ctx": "ctxValue", "message": "messageValue", "string": "stringValue"} {
		if got := (channel{}).parameter(value); got != want {
			t.Errorf("%s is %s, want %s", value, got, want)
		}
	}
	// The package has the name only in a method that uses it.
	if got := (channel{}).parameter("schemas"); got != "schemas" {
		t.Error(got)
	}
	if got := (channel{message: schema.TypeRef{Schema: "changes"}}).parameter("schemas"); got != "schemasValue" {
		t.Error(got)
	}
}
