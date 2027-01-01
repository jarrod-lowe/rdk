package stepfunction

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// rdk counts the size of the limit, and writes what it lets through, as the lambda package has them.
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
		return strings.Join(slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "#") }), "\n")
	}
	if got, want := policy(New().ModuleFS()), policy(lambda.New().ModuleFS()); got != want {
		t.Errorf("the module has\n%s\nand a function's has\n%s", got, want)
	}
	rule := schema.RegionRule{Allowed: []string{"ap-southeast-4", "ap-southeast-2"}, Accepted: []string{"us-west-2"}}
	if got, _ := New().RegionInputs(nil, rule)["regions"].([]string); !slices.Equal(got, []string{"ap-southeast-2", "ap-southeast-4", "us-west-2"}) {
		t.Errorf("%v", got)
	}
}
