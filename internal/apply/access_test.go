package apply

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const newsYAML = `kind: terraform
name: news
description: Where announcements go
outputs:
  topic_arn: { description: ARN of the topic }
  table_arn: { description: ARN of the table }
access:
  publish:
    description: Announce something
    statements:
      - Effect: Allow
        Action: sns:Publish
        Resource: "${outputs.topic_arn}"
    values: [topic_arn]
  read:
    description: Read old announcements
    statements:
      - Effect: Allow
        Action: [dynamodb:Query, dynamodb:GetItem]
        Resource: ["${outputs.table_arn}", "${outputs.table_arn}/index/*"]
        Condition: { StringLike: { "aws:PrincipalArn": "arn:aws:iam::${account}:role/${prefix}-*" } }
    values: [topic_arn, table_arn]
  watch:
    description: Know where the topic is
    values: [topic_arn]
`

// accessRepo has the module above, the module nightly, a bucket and a function, whose
// connections are given.
func accessRepo(fn, nightly string) map[string]string {
	return map[string]string{
		"rdk/news.yaml": newsYAML, "go.mod": goModText,
		"rdk/fn.yaml":      lambdaYAMLNamed("fn") + fn,
		"rdk/nightly.yaml": rawText + nightly,
	}
}

func moduleInputs(t *testing.T, read func(string) ([]byte, error), name string) map[string]any {
	t.Helper()
	raw, err := read("rdk-managed/terraform/main.tf.json")
	if err != nil {
		t.Fatal(err)
	}
	var root struct{ Module map[string]map[string]any }
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	return root.Module[name]
}

func TestAFunctionGetsWhatAModuleOffers(t *testing.T) {
	m := rawRepo(t, "", accessRepo("connections:\n  news: [{ profile: publish }, { profile: read }]\n", ""))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	fn := moduleInputs(t, m.ReadFile, "fn")
	policies, _ := fn["access_policies"].(map[string]any)
	text, _ := policies["news"].(string)
	if len(policies) != 1 || !strings.HasPrefix(text, "${jsonencode({") || !strings.HasSuffix(text, "})}") {
		t.Fatalf("access_policies = %v", fn["access_policies"])
	}
	for _, want := range []string{
		`"Action"="sns:Publish","Resource"="${module.news.topic_arn}"}`,
		`"Action"="dynamodb:Query","Resource"=["${module.news.table_arn}","${module.news.table_arn}/index/*"]`,
		`"arn:aws:iam::${var.deployment.account}:role/demo-${var.environment.name}-*"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %s in\n%s", want, text)
		}
	}
	if strings.Count(text, `"Sid"="Access`) != 3 {
		t.Errorf("not one statement for each action:\n%s", text)
	}
	values, _ := fn["connection_values"].(map[string]any)
	if len(values) != 2 || values["NEWS_TOPIC_ARN"] != "${module.news.topic_arn}" || values["NEWS_TABLE_ARN"] != "${module.news.table_arn}" {
		t.Errorf("connection_values = %v", values)
	}
	if _, has := fn["policy_statements"]; has {
		t.Error("policy_statements too")
	}
}

func TestAModuleGetsWhatAModuleOffers(t *testing.T) {
	m := rawRepo(t, "", accessRepo("", "connections:\n  news: [{ profile: publish }]\n"))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	news, _ := moduleInputs(t, m.ReadFile, "nightly")["news"].(map[string]any)
	policy, _ := news["policy_json"].(string)
	if len(news) != 2 || news["topic_arn"] != "${module.news.topic_arn}" || !strings.HasPrefix(policy, "${jsonencode(") {
		t.Errorf("var.news = %v", news)
	}
	variables, err := m.ReadFile("terraform/nightly/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(variables), "    policy_json = string\n") || !strings.Contains(string(variables), "    topic_arn   = string\n") {
		t.Errorf("variables.tf:\n%s", variables)
	}
	main, err := m.ReadFile("terraform/nightly/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(main), "#   policy = var.news.policy_json\n") {
		t.Errorf("main.tf:\n%s", main)
	}
}

// With values alone, no policy: IAM does not control the use.
func TestAProfileOfValuesGivesNoPolicy(t *testing.T) {
	m := rawRepo(t, "", accessRepo("connections:\n  news: [{ profile: watch }]\n", "connections:\n  news: [{ profile: watch }]\n"))
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if got := moduleInputs(t, m.ReadFile, "fn"); got["access_policies"] != nil || got["connection_values"] == nil {
		t.Errorf("fn = %v", got)
	}
	if news, _ := moduleInputs(t, m.ReadFile, "nightly")["news"].(map[string]any); len(news) != 1 {
		t.Errorf("var.news = %v", news)
	}
	// An output's length is never known, and one ARN is no reason to say so each time.
	if got := warningsOf(res, diag.CodeEnvironmentSizeUnchecked); len(got) != 0 {
		t.Errorf("warnings = %v", got)
	}
}

func TestWhatAccessAndItsUseMayNotSay(t *testing.T) {
	statement := func(action, resource string) string {
		return "access: { x: { description: d, statements: [{ Effect: Allow, Action: \"" + action + "\", Resource: \"" + resource + "\" }] } }\n"
	}
	declared := "outputs: { topic_arn: { description: d } }\n"
	for name, tc := range map[string]struct {
		fn, nightly       string
		code, field, says string
	}{
		"a profile that is not there": {"connections:\n  news: [{ profile: publihs }]\n", "", diag.CodeFieldNotInChoices, "connections.news[0].profile", "publish"},
		"no profile":                  {"connections:\n  news: [{}]\n", "", diag.CodeMissingField, "connections.news[0].profile", "profile"},
		"a module with no access":     {"connections:\n  nightly: [{ profile: x }]\n", "", diag.CodeConnectionTargetNoOffer, "connections.nightly", "rdk/nightly.yaml"},
		"the same profile twice":      {"connections:\n  news: [{ profile: read }, { profile: publish }, { profile: read }]\n", "", diag.CodeConnectionMultiple, "connections.news[2]", "connections.news[0]"},
		"the same of a bucket twice":  {"connections:\n  photos: [{ profile: read-only, folder: a }, { profile: read-only }, { profile: read-only, folder: a }]\n", "", diag.CodeConnectionMultiple, "connections.photos[2]", "connections.photos[0]"},
		"a folder with a wildcard":    {"connections:\n  photos: [{ folder: \"a*\" }]\n", "", diag.CodeFieldBadFormat, "connections.photos[0].folder", "no wildcard"},
		"an empty profile":            {"", "access: { x: { description: d } }\n", diag.CodeAccessEmpty, "access.x", "statements"},
		"empty statements":            {"", "access: { x: { description: d, statements: [] } }\n", diag.CodePermissionBadStatement, "access.x.statements", "empty"},
		"no values":                   {"", "access: { x: { description: d, values: [] } }\n", diag.CodeAccessEmpty, "access.x", "statements"},
		"no profiles":                 {"", "access: {}\n", diag.CodeAccessEmpty, "access", "remove"},
		"undescribed":                 {"", "access: { x: { values: [topic_arn] } }\n", diag.CodeMissingField, "access.x.description", ""},
		"a name for a profile":        {"", "access: { \"X y\": { description: d } }\n", diag.CodeFieldBadFormat, "", ""},
		"an undeclared output":        {"", declared + statement("sns:Publish", "${outputs.topic_am}"), diag.CodeReferenceOutputUnknown, "access.x.statements[0].Resource", "topic_arn"},
		"an undeclared value":         {"", declared + "access: { x: { description: d, values: [topic_am] } }\n", diag.CodeReferenceOutputUnknown, "access.x.values[0]", "topic_arn"},
		"a value named policy_json":   {"", "outputs: { policy_json: { description: d } }\naccess: { x: { description: d, values: [policy_json] } }\n", diag.CodeInputNameReserved, "access.x.values[0]", "policy_json"},
		"a refused service":           {"", statement("iam:CreateRole", "*"), diag.CodePermissionRefused, "access.x.statements[0].Action", "boundary"},
		"an output in permissions":    {"", declared + "permissions: [{ Effect: Allow, Action: \"sns:*\", Resource: \"${outputs.topic_arn}\" }]\n", diag.CodePermissionBadPlaceholder, "permissions[0].Resource", "could not see"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(rawRepo(t, "", accessRepo(tc.fn, tc.nightly)), "v")
			wantCodes(t, err, tc.code)
			var d *diag.Error
			if !errors.As(err, &d) || tc.field != "" && d.Field != tc.field || !strings.Contains(d.Summary+d.Hint, tc.says) {
				t.Errorf("got %+v", err)
			}
		})
	}
}

// What an approver reads is on one line, with nothing that cannot be seen.
func TestAProfilesDescriptionIsPlain(t *testing.T) {
	for _, bad := range []string{`"two\nlines"`, `"zero\u200bwidth"`, `"two  spaces"`, `"{{resolve}}"`} {
		_, err := Run(rawRepo(t, "", accessRepo("", "outputs: { a: { description: d } }\naccess: { x: { description: "+bad+", values: [a] } }\n")), "v")
		var d *diag.Error
		if !errors.As(err, &d) || !slices.Contains([]string{"access.x.description"}, d.Field) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// The README says who may do what, on what, and which profiles nothing connects to.
func TestTheReadmeListsAccess(t *testing.T) {
	m := rawRepo(t, "", accessRepo("connections:\n  news: [{ profile: read }]\n", ""))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	raw, err := m.ReadFile("rdk-managed/README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  - For: Read old announcements\n",
		"  - Allows: `dynamodb:Query` on `module.news.table_arn` and `module.news.table_arn/index/*`, with a condition\n",
		"- Access `publish`: Announce something. Nothing connects to it\n  - `sns:Publish` on `${outputs.topic_arn}`\n",
		"- Access `read`: Read old announcements\n",
		"- Access `watch`: Know where the topic is. Nothing connects to it\n",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the README has no %q", want)
		}
	}
}

// What `permissions` checks against the environments and their deployments holds here
// too.
func TestAccessIsCheckedAgainstTheEnvironments(t *testing.T) {
	statement := func(resource string) string {
		return "access: { x: { description: d, statements: [{ Effect: Allow, Action: \"sns:Publish\", Resource: \"" + resource + "\" }] } }\n"
	}
	res, err := Run(rawRepo(t, "", accessRepo("", statement("arn:aws:sns:*:*:demo-dev-x"))), "v")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range res.Warnings {
		if w.Code == diag.CodePermissionNameWrittenOut {
			got = append(got, w.File+" "+w.Field)
		}
	}
	if !slices.Equal(got, []string{"nightly.yaml access.x.statements[0].Resource"}) {
		t.Errorf("warnings = %v", got)
	}
}

// The boundary is one policy, and rdk's own statements are in it already.
func TestTooMuchAccess(t *testing.T) {
	module := func(name string, statements int, reason string) string {
		var b strings.Builder
		b.WriteString("kind: terraform\nname: " + name + "\ndescription: d\naccess:\n  x:\n    description: d\n    statements:\n")
		for i := range statements {
			fmt.Fprintf(&b, "      - { Effect: Allow, Action: \"dynamodb:Get%d*\", Resource: \"arn:aws:dynamodb:*:*:table/${prefix}-%s-%d\"%s }\n", i, name, i, reason)
		}
		return b.String()
	}
	// Together they are too much, and most of it is from big.
	files := map[string]string{"rdk/big.yaml": module("big", 18, ""), "rdk/small.yaml": module("small", 2, "")}
	_, err := Run(rawRepo(t, "", files), "v")
	wantCodes(t, err, diag.CodePermissionsTooLarge)
	var d *diag.Error
	if !errors.As(err, &d) || d.File != "big.yaml" || d.Field != "access" || !strings.Contains(d.Summary, "6144") || !strings.Contains(d.Summary, "big (") || !strings.Contains(d.Summary, "small (") || strings.Index(d.Summary, "big (") > strings.Index(d.Summary, "small (") {
		t.Errorf("%+v", err)
	}
	// Three fit in what rdk leaves of the boundary. Five did until vector buckets (DD-67) took 560 characters, and four
	// until step functions (DD-80) took 430.
	if _, err := Run(rawRepo(t, "", map[string]string{"rdk/big.yaml": module("big", 3, "")}), "v"); err != nil {
		t.Error(err)
	}
}

func TestTheRepositoryAsksForApproval(t *testing.T) {
	m := rawRepo(t, "", accessRepo("connections:\n  news: [{ profile: publish }]\n", ""))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	var environments struct {
		Permissions []struct {
			ID          string
			Definitions []string
		}
		Environments []map[string]any
	}
	var list struct{ Grants []struct{ ID, Label string } }
	for file, into := range map[string]any{"rdk-managed/pipeline/environments.json": &environments, "rdk-managed/bootstrap/permissions.json": &list} {
		raw, err := m.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, into); err != nil {
			t.Fatal(err)
		}
	}
	if len(environments.Permissions) != 3 || len(list.Grants) != 3 || environments.Environments[0]["roles_base_sha256"] == nil {
		t.Fatalf("%+v\n%+v", environments, list)
	}
	policy, _ := moduleInputs(t, m.ReadFile, "fn")["access_policies"].(map[string]any)
	found := false
	for i, p := range environments.Permissions {
		if p.ID != list.Grants[i].ID || !strings.HasPrefix(p.ID, "Access") || !slices.Equal(p.Definitions, []string{"news"}) {
			t.Errorf("%+v", p)
		}
		// By this bootstrap.sh finds the roles that still need an entry.
		found = found || strings.Contains(policy["news"].(string), `"Sid"="`+list.Grants[i].Label+`"`)
	}
	if !found {
		t.Errorf("no id of the boundary is in %v", policy)
	}
}
