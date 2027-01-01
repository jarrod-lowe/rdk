package scheduledtests

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// The size of the policy is counted from the package lambda's copy.
func TestTheLimitOnRegionsIsThatOfAFunction(t *testing.T) {
	policy := func(module fs.FS) string {
		t.Helper()
		b, err := fs.ReadFile(module, "regions.tf")
		if err != nil {
			t.Fatal(err)
		}
		_, text, found := strings.Cut(string(b), "resource \"aws_iam_role_policy\" \"regions\"")
		if !found {
			t.Fatal("it has no policy for the Regions")
		}
		return text
	}
	if got, want := policy(New().ModuleFS()), policy(lambda.New().ModuleFS()); got != want {
		t.Errorf("got%s\nwant%s", got, want)
	}
	rule := schema.RegionRule{Allowed: []string{"ap-southeast-4", "ap-southeast-2"}, Accepted: []string{"us-west-2"}}
	if got, _ := New().RegionInputs(nil, rule)["regions"].([]string); !slices.Equal(got, []string{"ap-southeast-2", "ap-southeast-4", "us-west-2"}) {
		t.Errorf("%v", got)
	}
}
