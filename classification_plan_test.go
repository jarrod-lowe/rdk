package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// planned is one resource of a plan.
type planned struct {
	Address string
	Type    string
	Values  map[string]any
	Unknown map[string]any `json:"after_unknown"`
}

// planOf plans a whole project that has nothing in AWS yet, whatever kinds it has, for its environment dev. The fake
// answers only what a plan reads, and AWS is asked for nothing else.
func planOf(t *testing.T, tf, work string) []planned {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(string(body), "Action=GetCallerIdentity"):
			fmt.Fprint(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
		case strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".ListUserPools"):
			fmt.Fprint(w, `{"UserPools": []}`)
		case strings.Contains(string(body), "Action=DescribeType"):
			w.Header().Set("Content-Type", "text/xml")
			fmt.Fprintf(w, `<DescribeTypeResponse xmlns="http://cloudformation.amazonaws.com/doc/2010-05-15/"><DescribeTypeResult><Schema>%s</Schema></DescribeTypeResult></DescribeTypeResponse>`,
				strings.ReplaceAll(fmt.Sprintf(anyType, "AWS::Any::X"), `"`, "&quot;"))
		case strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".ValidateStateMachineDefinition"):
			w.Header().Set("Content-Type", "application/x-amz-json-1.0")
			fmt.Fprint(w, `{"result": "OK", "diagnostics": []}`)
		case strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".GetParametersByPath"): // the one API of another project
			fmt.Fprint(w, `{"Parameters": [{"Name": "/published/dev/acme-mailer/letters/arn", "Type": "String", "Value": "arn:aws:execute-api:ap-southeast-2:123456789012:a1b2c3d4e5"},
{"Name": "/published/dev/acme-mailer/letters/url", "Type": "String", "Value": "https://a1b2c3d4e5.execute-api.ap-southeast-2.amazonaws.com"}]}`)
		default:
			t.Errorf("the plan asks AWS for %s %s %s %s", r.Method, r.URL, r.Header.Get("X-Amz-Target"), body)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	files := map[string]string{
		"test_override.tf.json": `{"terraform": {"backend": {"local": {}}}}`,
		"../deployment.json": `{"deployment": {"account": "123456789012", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:on-call",
"repository": {"owner": "acme-org", "owner_id": "41766555", "name": "x", "id": "1508062318"},
"dns_zones": {"main": {"type": "route53", "zone_id": "Z0123456789ABCDEFGHIJ", "role": "", "names": {"api": "api.dev.example.com", "login": "login.dev.example.com", "mail": "mail.dev.example.com"}, "leaving": []}}}}`,
	}
	definitions, err := filepath.Glob(filepath.Join(work, apply.DefsDir, "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range definitions { // more than there are functions, which does no harm
		files["../../.rdk/build/"+strings.TrimSuffix(filepath.Base(p), ".yaml")+".zip"] = "not really a zip"
	}
	writeFiles(t, dir, files)
	initTerraform(t, tf, dir)
	runTerraform(t, tf, dir, "workspace", "new", "dev")
	cmd := terraformCommand(tf, dir, "plan", "-input=false", "-no-color", "-out=p.tfplan", "-var-file=environments/dev.tfvars.json", "-var-file=../deployment.json")
	cmd.Env = append(cmd.Env, "AWS_ENDPOINT_URL="+server.URL, "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none")
	if out, err := terraformOutput(cmd); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := terraformOutput(terraformCommand(tf, dir, "show", "-json", "p.tfplan"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var plan struct {
		Changes []struct {
			Address, Type, Mode string
			Change              struct {
				After   map[string]any
				Unknown map[string]any `json:"after_unknown"`
			}
		} `json:"resource_changes"`
	}
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatal(err)
	}
	var made []planned
	for _, r := range plan.Changes {
		if r.Mode == "managed" {
			made = append(made, planned{r.Address, r.Type, r.Change.After, r.Change.Unknown})
		}
	}
	return made
}

// The lines that say which data something is: of a definition, of a connection, of a call, and of a function's result, log and traces.
var (
	classificationLine = regexp.MustCompile(`(?m)^ *(data_classification|allowed_data_classifications|classification_reason|classification_lowered_from|x-rdk-data-classification|x-rdk-classification-[a-z-]+): .*\n`)
	classificationItem = regexp.MustCompile(`(?m)^( *- )data_classification: .*$`)
	resultOfFunction   = regexp.MustCompile(`(?m)^ *\$(output|logs|traces):\n *- \{\}\n`)
	noConnections      = regexp.MustCompile(`(?m)^connections:\n(\S|\z)`)
)

func withoutClassifications(text []byte) []byte {
	text = classificationItem.ReplaceAll(classificationLine.ReplaceAll(text, nil), []byte("${1}{}"))
	return noConnections.ReplaceAll(resultOfFunction.ReplaceAll(text, nil), []byte("$1"))
}

// The tags are on what AWS would make, beside the provider's own. With the limit on the Regions of functions, step functions and tests they are all that
// classifications change there. The
// project has every kind that makes something, so a plan with the real provider covers each type of resource.
func TestAPlanHasTheClassificationOfEverything(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	work, plain := goldenProject(t, "data-classification"), goldenProject(t, "data-classification")
	definitions, err := filepath.Glob(filepath.Join(plain, apply.DefsDir, "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range definitions {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(string(b), "kind: policy/data-classification\n") {
			err = os.Remove(p)
		} else {
			err = os.WriteFile(p, withoutClassifications(b), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	document := filepath.Join(plain, "api", "openapi.yaml")
	b, err := os.ReadFile(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(document, withoutClassifications(b), 0o644); err != nil {
		t.Fatal(err)
	}
	applyNew(t, work)
	applyNew(t, plain)

	class := map[string]string{ // of each call of a module
		"site": "public", "site-files": "public",
		"events": "internal", "jobs": "internal", "live": "internal", "logged-in": "internal", "smoke": "internal", "tidy": "internal", "web-key": "internal",
		"api": "protected", "ask": "protected", "best-first": "protected", "core": "protected", "files": "protected", "may-listen": "protected", "people": "protected",
		"mail-key": "protected", "old-mail-key": "protected", "shared-key": "rdk:any",
		"count": "protected", "totals": "protected", "resize": "protected", "search": "protected", "threads": "protected", "watch": "protected", "worker": "protected",
		"haiku": "rdk:none", "scratch": "rdk:none", "nightly": "rdk:none", "sign-ins": "rdk:none", "rdk_cdn_numbers": "rdk:none", "rdk_published_addresses": "rdk:none",
	}
	got, tagged, pools, limited, canary := map[string]map[string]any{}, map[string]bool{}, 0, map[string]any{}, map[string]any{}
	for _, r := range planOf(t, tf, work) {
		module := strings.Split(r.Address, ".")[1]
		if r.Address == "module."+module+".aws_iam_role_policy.regions[0]" {
			text, _ := r.Values["policy"].(string)
			limited[module] = jsonOf(t, text)
			continue
		}
		// The same limit for the tests of new versions (DD-86).
		if r.Address == "module."+module+".aws_iam_role_policy.canary_regions[0]" {
			text, _ := r.Values["policy"].(string)
			canary[module] = jsonOf(t, text)
			continue
		}
		got[r.Address] = r.Values
		if state, known := r.Values["desired_state"].(string); known { // not for a subscriber: see TestSubscribersAreMadeAndDeletedOneAtATime
			const tag = `"rdk:classification":"protected",`
			if !strings.Contains(state, tag) {
				t.Errorf("%s asks for %s, want the tag %s", r.Address, state, tag)
			}
			r.Values["desired_state"], pools = strings.Replace(state, tag, "", 1), pools+1
		}
		tags, can := r.Values["tags_all"].(map[string]any)
		if !can {
			if _, unknown := r.Unknown["tags_all"]; unknown && r.Type != "aws_apigatewayv2_stage" {
				t.Errorf("%s: its tags are not known in a plan", r.Address)
			}
			continue
		}
		want := class[module]
		if r.Type == "aws_acm_certificate" || r.Type == "aws_cloudwatch_metric_alarm" {
			want = "rdk:none"
		}
		if r.Address == "module.count.aws_cloudwatch_log_group.this" { // its definition says another under $logs
			want = "internal"
		}
		if want == "" || tags[kind.TagClassification] != want || tags["rdk:project"] != "demo" || tags["rdk:environment"] != "dev" {
			t.Errorf("%s has the tags %v, want the classification %q and the provider's own", r.Address, tags, want)
		}
		tagged[r.Type] = true
		delete(tags, kind.TagClassification)
		if own, _ := r.Values["tags"].(map[string]any); own != nil {
			if delete(own, kind.TagClassification); len(own) == 0 {
				r.Values["tags"] = nil
			}
		}
	}

	if diff := cmp.Diff(map[string]any{"watch": limited["watch"]}, canary); diff != "" || canary["watch"] == nil {
		t.Errorf("the tests of new versions have another limit on Regions than the others:\n%s", diff)
	}

	without := map[string]map[string]any{}
	for _, r := range planOf(t, tf, plain) {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "classification") {
			t.Errorf("a project with no classifications has one: %s", b)
		}
		if own, _ := r.Values["tags"].(map[string]any); own != nil && len(own) == 0 {
			r.Values["tags"] = nil
		}
		without[r.Address] = r.Values
	}
	if diff := cmp.Diff(without, got); diff != "" {
		t.Errorf("classifications change more than the tags and the limit on Regions (-without +with):\n%s", diff)
	}
	// And each function and step function with data that may be only in some Regions has the limit, as rdk counts its size.
	limit := jsonOf(t, lambda.RegionsPolicy(schema.RegionRule{Allowed: []string{"ap-southeast-2", "ap-southeast-4"}}, "ap-southeast-2"))
	if diff := cmp.Diff(map[string]any{"api": limit, "ask": limit, "count": limit, "may-listen": limit, "resize": limit, "totals": limit, "watch": limit, "worker": limit}, limited); diff != "" {
		t.Errorf("the limits on Regions (-want +got):\n%s", diff)
	}

	if pools != 1 {
		t.Errorf("the plan has %d user pools, want 1", pools)
	}
	for what, tag := range tagsFile(t) {
		if strings.HasPrefix(what, "aws_") && strings.HasSuffix(tag, "_tag") && !tagged[what] {
			t.Errorf("the project makes no %s, so this did not check it: add one to testdata/golden/data-classification", what)
		}
	}
}

func jsonOf(t *testing.T, text string) any {
	t.Helper()
	var out any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v in %q", err, text)
	}
	return out
}

func tagsFile(t *testing.T) map[string]string {
	t.Helper()
	var out map[string]string
	if err := json.Unmarshal([]byte(mustRead(t, "internal/kind/testdata/tags.json")), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Which types can have tags is the provider's to say, and a new version can have more.
func TestTheProviderHasTheSameTypesWithTags(t *testing.T) {
	t.Parallel()
	tf, dir := terraformBinary(t), t.TempDir()
	writeFiles(t, dir, map[string]string{"main.tf.json": pinnedProvider})
	initTerraform(t, tf, dir)
	out, err := terraformOutput(terraformCommand(tf, dir, "providers", "schema", "-json"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var schemas struct {
		Providers map[string]struct {
			Resources map[string]struct {
				Block struct{ Attributes map[string]any }
			} `json:"resource_schemas"`
		} `json:"provider_schemas"`
	}
	if err := json.Unmarshal([]byte(out), &schemas); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for name, p := range schemas.Providers {
		if !strings.HasSuffix(name, "/hashicorp/aws") {
			continue
		}
		for what, tag := range tagsFile(t) {
			if !strings.HasPrefix(what, "aws_") {
				continue
			}
			r, ok := p.Resources[what]
			if !ok {
				t.Errorf("the provider has no %s", what)
			}
			checked++
			if _, can := r.Block.Attributes["tags"]; can == (tag == "cannot have tags") {
				t.Errorf("the provider can tag a %s: %v, and internal/kind/testdata/tags.json says: %s", what, can, tag)
			}
		}
	}
	if checked < 40 {
		t.Errorf("only %d types were checked", checked)
	}
}
