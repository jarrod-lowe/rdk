package environment

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

func TestSchemaIsDocumented(t *testing.T) {
	s := New().Schema()
	if s.Name != "environment" || s.Description == "" {
		t.Fatalf("schema = %+v", s)
	}
	want := []string{"name", "description", "type", "account", "region"}
	if len(s.Fields) != len(want) {
		t.Fatalf("fields = %d, want %d", len(s.Fields), len(want))
	}
	for i, f := range s.Fields {
		if f.Name != want[i] || !f.Required || f.Description == "" || f.Example == "" {
			t.Errorf("field %d = %+v", i, f)
		}
	}
}

func TestFromAttrs(t *testing.T) {
	got := FromAttrs(map[string]any{"name": "stage", "type": "stage", "account": "123456789012", "region": "ap-southeast-2", "description": "x"})
	want := naming.Environment{Name: "stage", Type: "stage", Account: "123456789012", Region: "ap-southeast-2"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
