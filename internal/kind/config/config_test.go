package config_test

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func TestTheConfigHoldsOnlyTheProjectName(t *testing.T) {
	k := config.New().Schema()
	if len(k.Fields) != 1 || k.Fields[0].Name != "name" || !k.Fields[0].Required {
		t.Fatalf("fields = %+v, want name only", k.Fields)
	}
	if _, err := parse.ValidateSettings("config.yaml", "", k.Fields, map[string]any{"name": "p"}); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaIsDocumented(t *testing.T) {
	k := config.New().Schema()
	if k.Description == "" || !strings.Contains(k.Description, "rdk/deployments/") {
		t.Errorf("description = %q, want it to say where deployment data is", k.Description)
	}
	for _, f := range k.Fields {
		if f.Description == "" || f.Example == "" {
			t.Errorf("field %q lacks a description or example", f.Name)
		}
	}
}

// The fields that moved are reported together, in order, each saying where it
// went. Nothing else is told as moved.
func TestMovedFieldsAreReportedInOrderWithTheirNewHome(t *testing.T) {
	moved := config.New().Schema().Moved
	if moved == nil {
		t.Fatal("no Moved hook")
	}
	if got := moved(map[string]any{"name": "p"}); len(got) != 0 {
		t.Fatalf("a config with nothing old reports %+v", got)
	}
	got := moved(map[string]any{"name": "p", "state": map[string]any{}, "repository_owner_id": "2", "repository_id": "1", "repository": "Acme-Org/acme", "bogus": 1})
	var fields []string
	for _, fe := range got {
		fields = append(fields, fe.Field)
		if fe.Code != diag.CodeFieldMoved || !strings.Contains(fe.Summary, "rdk/deployments/") || fe.Hint == "" {
			t.Errorf("%s: %+v", fe.Field, fe)
		}
	}
	if strings.Join(fields, ",") != "repository,repository_id,repository_owner_id,state" {
		t.Errorf("fields = %v", fields)
	}
	// A repository that is a valid owner/name says the exact file to create; any
	// other value is not echoed.
	if !strings.Contains(got[0].Summary, "rdk/deployments/github.com/Acme-Org/acme.yaml") {
		t.Errorf("summary = %q", got[0].Summary)
	}
	bad := moved(map[string]any{"repository": "not a repo\nwith a newline"})
	if len(bad) != 1 || strings.Contains(bad[0].Summary+bad[0].Hint, "newline") || !strings.Contains(bad[0].Summary, "<host>/<owner>/<repo>.yaml") {
		t.Errorf("bad repository: %+v", bad)
	}
	if odd := moved(map[string]any{"repository": 12345}); len(odd) != 1 {
		t.Errorf("a number as the repository: %+v", odd)
	}
}
