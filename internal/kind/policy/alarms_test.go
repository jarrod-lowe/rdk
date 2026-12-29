package policy

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestAlarmsHasToSaySomething(t *testing.T) {
	validate := NewAlarms().Schema().Validate
	for _, v := range []any{nil, map[string]any{}} {
		if fe := validate(map[string]any{"send": v}); fe == nil || fe.Code != diag.CodeMissingField || fe.Field != "send" || fe.Hint == "" {
			t.Errorf("%v: %+v", v, fe)
		}
	}
	if fe := validate(map[string]any{"send": map[string]any{"dev": false}}); fe != nil {
		t.Errorf("%+v", fe)
	}
}
