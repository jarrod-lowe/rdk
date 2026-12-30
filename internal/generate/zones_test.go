package generate

import (
	"encoding/json"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func zoneDefs() []parse.Definition {
	defs := namedDefs()
	for _, name := range []string{"main", "eu-names"} {
		defs = append(defs, parse.Definition{Kind: "dns-zone", Name: name, File: name + ".yaml", Attrs: map[string]any{"name": name, "description": "d"}})
	}
	return defs
}

// Only a project with a zone has them in the variable, so an upgrade changes nothing for the others.
func TestZonesAreInTheVariableOnlyIfThereAreAny(t *testing.T) {
	variable := func(defs []parse.Definition) string {
		return buildFiles(t, defs, naming.Table{})["rdk-managed/terraform/variables.tf.json"]
	}
	if v := variable(namedDefs()); strings.Contains(v, "dns_zones") {
		t.Errorf("without a zone: %s", v)
	}
	deployment := parseJSON(t, variable(zoneDefs()))["variable"].(map[string]any)["deployment"].(map[string]any)
	if typ := deployment["type"].(string); !strings.Contains(typ, "dns_zones=map(object({type=string,zone_id=string,role=string,names=map(string),leaving=list(string)}))") {
		t.Errorf("the type is %s", typ)
	}
	if checks := deployment["validation"].([]any); len(checks) != 5 {
		t.Errorf("%d validations, want 5", len(checks))
	}
}

func TestEachZoneHasAProviderOfItsOwn(t *testing.T) {
	files := buildFiles(t, zoneDefs(), naming.Table{})
	doc := parseJSON(t, files["rdk-managed/terraform/providers.tf.json"])
	aliases := []any{}
	for _, p := range doc["provider"].(map[string]any)["aws"].([]any)[1:] {
		p := p.(map[string]any)
		aliases = append(aliases, p["alias"])
		if strings.HasPrefix(p["alias"].(string), "dns_") {
			if p["default_tags"] != nil || len(p["allowed_account_ids"].([]any)) != 1 || p["dynamic"].(map[string]any)["assume_role"] == nil {
				t.Errorf("%v", p)
			}
		}
	}
	if diff := cmp.Diff([]any{"untagged", "dns_eu-names", "dns_main"}, aliases); diff != "" {
		t.Errorf("aliases (-want +got):\n%s", diff)
	}
	for name, m := range parseJSON(t, files["rdk-managed/terraform/main.tf.json"])["module"].(map[string]any) {
		var want any
		if name == "main" || name == "eu-names" {
			want = map[string]any{"aws": "aws.dns_" + name}
		}
		if diff := cmp.Diff(want, m.(map[string]any)["providers"]); diff != "" {
			t.Errorf("the providers of %s (-want +got):\n%s", name, diff)
		}
	}
	// What the session with a role may do. Each change is of this environment's names, and has the
	// check that the condition's key is there.
	policies := doc["locals"].(map[string]any)["dns_session_policies"].(map[string]any)
	if len(policies) != 2 {
		t.Fatalf("%d policies", len(policies))
	}
	changes := 0
	for _, s := range policies["main"].(map[string]any)["Statement"].([]any) {
		s := s.(map[string]any)
		if s["Action"] != "route53:ChangeResourceRecordSets" {
			continue
		}
		changes++
		b, _ := json.Marshal(s)
		if s["Condition"].(map[string]any)["Null"] == nil || !strings.Contains(string(b), "ChangeResourceRecordSetsNormalizedRecordNames") || strings.Contains(string(b), "hostedzone/*") {
			t.Errorf("%s", b)
		}
	}
	if changes != 2 {
		t.Errorf("%d statements allow changes, want 2", changes)
	}
}

// The by-hand commands of the README give Terraform what the pipeline's scripts give it.
func TestTheReadmeWritesTheZonesForADeploymentByHand(t *testing.T) {
	table := tableFor("dev")
	readme := buildFiles(t, append(zoneDefs(), envDef("dev", "dev")), table)["rdk-managed/README.md"]
	line := regexp.MustCompile(`(?m)^jq -e --arg e "\$env" --arg ids "\$zone_ids" --arg leaving "\$leaving" '(.*)' "\$deployment" >"\$vars"$`).FindStringSubmatch(readme)
	if line == nil {
		t.Fatal("the README has no such command")
	}
	if strings.Contains(buildFiles(t, namedDefs(envDef("dev", "dev")), table)["rdk-managed/README.md"], "zone_ids") {
		t.Error("a project without a zone reads of zone_ids")
	}
	jq, err := exec.LookPath("jq")
	if err != nil {
		t.Skip("jq is not installed")
	}
	cmd := exec.Command(jq, "-c", "--arg", "e", "dev", "--arg", "ids", "main=Z01,other=Z02", "--arg", "leaving", "main=z.example.com,main=a.example.com", line[1]+" | .deployment.dns_zones")
	cmd.Stdin = strings.NewReader(`{"repository":"acme/app","environments":{"dev":{"dns_zones":{
		"main":{"type":"route53","domain":"example.com","zone_id":"","read_role":"","write_role":"","names":{"login":"login.example.com"}},
		"eu-names":{"type":"by-role","domain":"example.net","zone_id":"Z03","read_role":"r","write_role":"w","names":{}},
		"spare":{"type":"none","domain":"","zone_id":"","read_role":"","write_role":"","names":{}}}}}}`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := parseJSON(t, `{"main":{"type":"route53","zone_id":"Z01","role":"","names":{"login":"login.example.com"},"leaving":["a.example.com","z.example.com"]},
		"eu-names":{"type":"by-role","zone_id":"Z03","role":"w","names":{},"leaving":[]},"spare":{"type":"none","zone_id":"","role":"","names":{},"leaving":[]}}`)
	if diff := cmp.Diff(want, parseJSON(t, string(out))); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
}
