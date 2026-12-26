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

func TestAPolicyThatSaysNothingIsRefused(t *testing.T) {
	for name, attrs := range map[string]map[string]any{
		"no sizes": {},
		"no kind":  {"sizes": map[string]any{}},
		"no size":  {"sizes": map[string]any{"lambda": map[string]any{}}},
	} {
		if fe := validate(attrs); fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "sizes" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	if fe := validate(map[string]any{"sizes": map[string]any{"lambda": map[string]any{"large": map[string]any{}}}}); fe != nil {
		t.Errorf("%+v", fe)
	}
}
