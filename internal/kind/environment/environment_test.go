package environment

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
)

func TestSchemaIsDocumented(t *testing.T) {
	s := New().Schema()
	if s.Name != "environment" || s.Description == "" {
		t.Fatalf("schema = %+v", s)
	}
	want := []string{"name", "description", "type", "account"}
	if len(s.Fields) != len(want) {
		t.Fatalf("fields = %d, want %d", len(s.Fields), len(want))
	}
	for i, f := range s.Fields {
		if f.Name != want[i] || !f.Required || f.Description == "" || f.Example == "" {
			t.Errorf("field %d = %+v", i, f)
		}
	}
	acct, _ := s.Field("account")
	if !strings.Contains(acct.Description, "aws.accounts") || strings.Contains(acct.Example, `"`) {
		t.Errorf("account = %+v, want a name, and a description that says where the number is", acct)
	}
}

func TestFromAttrsHasTheAccountNameAndNoDeploymentData(t *testing.T) {
	got := FromAttrs(map[string]any{"name": "stage", "type": "stage", "account": "workloads-dev", "description": "x"})
	want := naming.Environment{Name: "stage", Type: "stage", Account: "workloads-dev"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestMovedFields(t *testing.T) {
	moved := New().Schema().Moved
	if got := moved(map[string]any{"name": "dev", "account": "workloads-dev"}); len(got) != 0 {
		t.Fatalf("a current environment reports %+v", got)
	}
	got := moved(map[string]any{"account": "123456789012", "region": "us-east-1", "reviewers": []any{"a"}})
	var fields []string
	for _, fe := range got {
		fields = append(fields, fe.Field)
		if fe.Code != diag.CodeFieldMoved || !strings.Contains(fe.Summary, "rdk/deployments/") || strings.Contains(fe.Summary+fe.Hint, "123456789012") {
			t.Errorf("%s: %+v", fe.Field, fe)
		}
	}
	if strings.Join(fields, ",") != "account,region,reviewers" {
		t.Errorf("fields = %v", fields)
	}
	for name, v := range map[string]any{"quoted": "012345678901", "unquoted": 123456789012, "short": 12345, "float": 1.5} {
		if got := moved(map[string]any{"account": v}); len(got) != 1 {
			t.Errorf("account %s (%v): %+v", name, v, got)
		}
	}
	for _, v := range []string{"workloads-dev", "a", "w123456789012", "1234567890123"} {
		if got := moved(map[string]any{"account": v}); len(got) != 0 {
			t.Errorf("account %q reported as moved", v)
		}
	}
}
