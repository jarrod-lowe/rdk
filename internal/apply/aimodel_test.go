package apply

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const modelText = "kind: ai-model\nname: rerank\ndescription: d\n"

// A module of the user's gets a model's policy whole, as it does one from `access`.
func TestAModuleOfTheUsersCanUseAModel(t *testing.T) {
	m := rawRepo(t, "", map[string]string{
		"go.mod":           goModText,
		"rdk/rerank.yaml":  modelText + "model: cohere.rerank-v3-5:0\nregion: us-west-2\n",
		"rdk/nightly.yaml": rawText + "connections:\n  rerank: [{}]\n",
	})
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "nightly")["rerank"]); got != "map[policy_json:${module.rerank.policy} profile_arn:${module.rerank.arn} region:${module.rerank.region}]" {
		t.Error(got)
	}
	readme, err := m.ReadFile("rdk-managed/README.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := "  - Policy statement, for the module to use: `bedrock:InvokeModel`, `bedrock:InvokeModelWithResponseStream`\n"; !strings.Contains(string(readme), want) {
		t.Errorf("the README does not have %q", want)
	}
	skeleton, err := m.ReadFile("terraform/nightly/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skeleton), "policy = var.rerank.policy_json") {
		t.Error("the module's skeleton does not use the policy")
	}
}

func TestWhatAModelMayNotBe(t *testing.T) {
	for name, c := range map[string]struct{ rest, code, field string }{
		"no model":           {"", diag.CodeMissingField, "model"},
		"an ARN":             {"model: arn:aws:bedrock:us-west-2::foundation-model/cohere.rerank-v3-5:0\n", diag.CodeFieldBadFormat, "model"},
		"a wildcard":         {"model: cohere.*\n", diag.CodeFieldBadFormat, "model"},
		"Terraform":          {"model: \"cohere.${var.x}\"\n", "", "model"},
		"no provider":        {"model: global.claude\n", diag.CodeFieldBadFormat, "model"},
		"a new geography":    {"model: mx.anthropic.claude-haiku-4-5\n", diag.CodeModelSourceUnclear, "model"},
		"no Region":          {"model: cohere.rerank-v3-5:0\nregion: Sydney\n", diag.CodeFieldBadFormat, "region"},
		"a Region that is *": {"model: cohere.rerank-v3-5:0\nregion: \"*\"\n", diag.CodeFieldBadFormat, "region"},
	} {
		_, err := Run(rawRepo(t, "", map[string]string{"rdk/rerank.yaml": modelText + c.rest}), "v")
		var d *diag.Error
		if !errors.As(err, &d) || c.code != "" && d.Code != c.code || d.Field != c.field || d.File != "rerank.yaml" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A model's policy counts towards what IAM takes for one role, though rdk only knows about
// how long it is.
func TestTooManyModels(t *testing.T) {
	files := map[string]string{"go.mod": goModText}
	connections := "connections:\n"
	for i := range 9 {
		files[fmt.Sprintf("rdk/m%d.yaml", i)] = fmt.Sprintf("kind: ai-model\nname: m%d\ndescription: d\nmodel: au.anthropic.claude-haiku-4-5-20251001-v1:0\n", i)
		connections += fmt.Sprintf("  m%d: [{}]\n", i)
	}
	files["rdk/fn.yaml"] = lambdaYAMLNamed("fn") + connections
	_, err := Run(rawRepo(t, "", files), "v")
	wantCodes(t, err, diag.CodePermissionsTooLarge)
}
