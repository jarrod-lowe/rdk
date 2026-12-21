package lambda

import (
	"reflect"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

func TestNameNeeds(t *testing.T) {
	env := naming.Environment{Name: "stage", Type: "stage", Account: "123456789012", Region: "ap-southeast-2"}
	got, err := New().NameNeeds(map[string]any{"name": "thumbnailer"}, env)
	if err != nil {
		t.Fatal(err)
	}
	want := []naming.Need{
		{Input: "name", Label: "function", Namespace: "aws/lambda-function/123456789012/ap-southeast-2",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}},
		{Input: "role_name", Label: "execution role", Namespace: "aws/iam-role/123456789012",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}},
		{Input: "log_group_name", Label: "log group", Namespace: "aws/log-group/123456789012/ap-southeast-2",
			Shape: naming.NameShape{Style: naming.Path, MinLength: 1, MaxLength: 512}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("needs = %+v\nwant    %+v", got, want)
	}
	for _, n := range got {
		if err := n.Shape.Valid(); err != nil {
			t.Errorf("%s: %v", n.Label, err)
		}
	}
}

// An environment missing its account or region cannot build a namespace; the
// error is the kind's, surfaced as internal by the caller (parse guarantees
// both are present).
func TestNameNeedsErrorsWithoutAnAccount(t *testing.T) {
	if _, err := New().NameNeeds(nil, naming.Environment{Name: "x"}); err == nil {
		t.Fatal("want an error")
	}
}
