package dashboard

import (
	"reflect"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

func TestModuleCall(t *testing.T) {
	got, err := New().ModuleCall(map[string]any{"name": "health", "description": "d"})
	if want := map[string]any{"environment": "${var.environment.name}"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
}

// AWS has one dashboard of a name in an account, for all Regions.
func TestTheNameIsTheAccounts(t *testing.T) {
	want := naming.Need{Input: "name", Label: "dashboard", Namespace: "aws/cloudwatch-dashboard/123456789012",
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 255}}
	for _, region := range []string{"ap-southeast-2", "us-east-1"} {
		needs, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: region})
		if err != nil || len(needs) != 1 || !reflect.DeepEqual(needs[0], want) {
			t.Errorf("%s: %+v, %v", region, needs, err)
		}
	}
	if _, err := New().NameNeeds(nil, naming.Environment{Name: "x"}); err == nil {
		t.Error("want an error without an account")
	}
}
