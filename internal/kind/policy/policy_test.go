package policy

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func TestOnlySizedSettingsCanBeInASize(t *testing.T) {
	low := 128
	k := New(
		schema.Kind{Name: "bucket", Fields: []schema.Field{{Name: "local", Type: schema.BoolType}}},
		schema.Kind{Name: "function", Fields: []schema.Field{
			{Name: "timeout", Type: schema.IntType},
			{Name: "memory", Type: schema.IntType, Required: true, Sized: true, Min: &low, Example: "256"},
		}},
	)
	sizes, ok := k.Schema().Field("sizes")
	if !ok || len(sizes.Fields) != 1 || sizes.Fields[0].Name != "function" {
		t.Fatalf("the kinds with sizes are %+v", sizes.Fields)
	}
	size := sizes.Fields[0].Item
	if len(size.Fields) != 1 || size.Fields[0].Name != "memory" {
		t.Fatalf("the settings in a size are %+v", size.Fields)
	}
	if value := size.Fields[0].Item; value.Type != schema.IntType || value.Min == nil || *value.Min != low {
		t.Errorf("a value does not have the setting's own rules: %+v", value)
	}
}

func TestOnlySettingsWithAnRdkDefaultCanHaveADefault(t *testing.T) {
	k := New(
		schema.Kind{Name: "bucket", Fields: []schema.Field{{Name: "local", Type: schema.BoolType, Default: true}}},
		schema.Kind{Name: "function", Fields: []schema.Field{
			{Name: "handler", Type: schema.StringType},
			{Name: "logs", Type: schema.IntType, RdkDefault: 30, IntChoices: []int{7, 30}, Example: "30"},
		}},
	)
	defaults, _ := k.Schema().Field("defaults")
	if len(defaults.Fields) != 1 || defaults.Fields[0].Name != "function" {
		t.Fatalf("the kinds with defaults are %+v", defaults.Fields)
	}
	settings := defaults.Fields[0].Fields
	if len(settings) != 1 || settings[0].Name != "logs" || settings[0].Required {
		t.Fatalf("the settings with defaults are %+v", settings)
	}
	if value := settings[0].Item; value.Type != schema.IntType || len(value.IntChoices) != 2 {
		t.Errorf("a value does not have the setting's own rules: %+v", value)
	}
}

func TestAPolicyThatSaysNothingIsRefused(t *testing.T) {
	for name, attrs := range map[string]map[string]any{
		"no sizes":   {},
		"no kind":    {"sizes": map[string]any{}},
		"no size":    {"sizes": map[string]any{"lambda": map[string]any{}}},
		"no default": {"defaults": map[string]any{"lambda": map[string]any{}}},
	} {
		if fe := validate(attrs); fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "sizes" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	for name, attrs := range map[string]map[string]any{
		"only sizes":    {"sizes": map[string]any{"lambda": map[string]any{"large": map[string]any{}}}},
		"only defaults": {"defaults": map[string]any{"lambda": map[string]any{"memory_mb": map[string]any{"prod": 256}}}},
	} {
		if fe := validate(attrs); fe != nil {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

// Beside others too, where it would otherwise be passed over in silence.
func TestADefaultWithNoValueIsRefused(t *testing.T) {
	empty := map[string]any{}
	for name, settings := range map[string]map[string]any{
		"alone":          {"log_retention_days": empty},
		"beside another": {"log_retention_days": empty, "timeout_seconds": map[string]any{"default": 20}},
	} {
		fe := validate(map[string]any{"defaults": map[string]any{"lambda": settings}})
		if fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "defaults.lambda.log_retention_days" || fe.Summary != `"defaults.lambda.log_retention_days" has no value` {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}
