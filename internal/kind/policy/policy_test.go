package policy

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

var low = 128

// function is a kind with one of each sort of setting.
var function = schema.Kind{Name: "function", Fields: []schema.Field{
	{Name: "handler", Type: schema.StringType},
	{Name: "memory", Type: schema.IntType, Required: true, Sized: true, RdkDefault: 128, Min: &low, Example: "256"},
	{Name: "logs", Type: schema.IntType, RdkDefault: 30, IntChoices: []int{7, 30}, Example: "30"},
}}

func TestAPolicyIsAboutOneKind(t *testing.T) {
	k := New("policy/function", function)
	if k.Name() != "policy/function" || k.Schema().Name != "policy/function" || !Is(k.Name()) || Is("function") || Is("policy") {
		t.Errorf("the name is %q", k.Name())
	}
}

func TestOnlySizedSettingsCanBeInASize(t *testing.T) {
	sizes, ok := New("policy/function", function).Schema().Field("sizes")
	if !ok {
		t.Fatal("no sizes")
	}
	if len(sizes.Item.Fields) != 1 || sizes.Item.Fields[0].Name != "memory" || !sizes.Item.Fields[0].Required {
		t.Fatalf("the settings in a size are %+v", sizes.Item.Fields)
	}
	if value := sizes.Item.Fields[0].Item; value.Type != schema.IntType || value.Min == nil || *value.Min != low {
		t.Errorf("a value does not have the setting's own rules: %+v", value)
	}
	if _, ok := New("policy/plain", schema.Kind{Name: "plain", Fields: function.Fields[2:]}).Schema().Field("sizes"); ok {
		t.Error("a policy about a kind with no sizes has the block")
	}
}

func TestOnlySettingsWithAnRdkDefaultCanHaveADefault(t *testing.T) {
	defaults, _ := New("policy/function", function).Schema().Field("defaults")
	settings := defaults.Fields
	if len(settings) != 2 || settings[0].Name != "memory" || settings[1].Name != "logs" || settings[0].Required || settings[1].Required {
		t.Fatalf("the settings with defaults are %+v", settings)
	}
	if value := settings[1].Item; value.Type != schema.IntType || len(value.IntChoices) != 2 {
		t.Errorf("a value does not have the setting's own rules: %+v", value)
	}
}

func TestAPolicyThatSaysNothingIsRefused(t *testing.T) {
	validate := New("policy/function", function).Schema().Validate
	for name, attrs := range map[string]map[string]any{
		"nothing":    {},
		"no size":    {"sizes": map[string]any{}},
		"no default": {"defaults": map[string]any{}},
	} {
		if fe := validate(attrs); fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "sizes" || fe.Summary != "the policy has no sizes and no defaults, so it says nothing" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	for name, attrs := range map[string]map[string]any{
		"only sizes":    {"sizes": map[string]any{"large": map[string]any{}}},
		"only defaults": {"defaults": map[string]any{"memory": map[string]any{"prod": 256}}},
	} {
		if fe := validate(attrs); fe != nil {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

// Beside others too, where it would otherwise be passed over in silence.
func TestADefaultWithNoValueIsRefused(t *testing.T) {
	validate := New("policy/function", function).Schema().Validate
	empty := map[string]any{}
	for name, settings := range map[string]map[string]any{
		"alone":          {"logs": empty},
		"beside another": {"logs": empty, "memory": map[string]any{"default": 256}},
	} {
		fe := validate(map[string]any{"defaults": settings})
		if fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "defaults.logs" || fe.Summary != `"defaults.logs" has no value` {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}
