package lambda

import (
	"encoding/json"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/schema"
)

// The size of the policy is counted from this package's copy. TestAPlanHasTheClassificationOfEverything, in the root package,
// compares the whole of it with what Terraform makes of the module.
func TestTheLimitOnRegionsIsTheModules(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "regions.tf")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(b), "NotAction = [")
	list, _, _ = strings.Cut(list, "]")
	var got []string
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(list, -1) {
		got = append(got, m[1])
	}
	if !slices.Equal(got, notHeldToRegions) {
		t.Errorf("the module has %v, and regions.go has %v", got, notHeldToRegions)
	}
}

func TestTheLimitOnRegions(t *testing.T) {
	regions := func(policy string) []string {
		t.Helper()
		var doc struct {
			Statement []struct {
				Effect    string
				Condition map[string]map[string][]string
			}
		}
		if err := json.Unmarshal([]byte(policy), &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Statement) != 1 || doc.Statement[0].Effect != "Deny" {
			t.Fatalf("%s", policy)
		}
		return doc.Statement[0].Condition["StringNotEquals"]["aws:RequestedRegion"]
	}
	rule := schema.RegionRule{Allowed: []string{"ap-southeast-2"}, Accepted: []string{"us-west-2"}, Level: "error"}
	if got := regions(RegionsPolicy(rule, "ap-southeast-4")); !slices.Equal(got, []string{"ap-southeast-2", "ap-southeast-4", "us-west-2"}) {
		t.Errorf("%v", got)
	}
	// Its own Region is one of them already, and a rule with none still leaves it that one.
	if got := regions(RegionsPolicy(rule, "us-west-2")); !slices.Equal(got, []string{"ap-southeast-2", "us-west-2"}) {
		t.Errorf("%v", got)
	}
	if got := regions(RegionsPolicy(schema.RegionRule{}, "eu-west-1")); !slices.Equal(got, []string{"eu-west-1"}) {
		t.Errorf("%v", got)
	}
	if size, real := RegionsPolicySize(rule), len(RegionsPolicy(rule, "ap-southeast-4")); size < real {
		t.Errorf("the size is %d, and a policy has %d", size, real)
	}
	if len(rule.Allowed) != 1 || rule.Allowed[0] != "ap-southeast-2" {
		t.Errorf("the rule was changed: %+v", rule)
	}
}
