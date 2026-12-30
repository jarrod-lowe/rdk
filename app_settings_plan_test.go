package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// What Terraform keeps of the settings of an app is what a plan compares, with the real Terraform:
// the resource of the golden project web-app, without the rest, which needs AWS.
func TestTheStateSaysWhatSettingsChange(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	want := filepath.Join("testdata", "golden", "web-app", "want")
	read := func(file string) (doc map[string]map[string]any) {
		b, err := os.ReadFile(filepath.Join(want, "terraform", file))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	const variable, name = "app_settings", "app_settings_web"
	resource := read("main.tf.json")["resource"]["terraform_data"].(map[string]any)[name]
	if resource == nil {
		t.Fatal("the golden project has no settings")
	}
	dir := t.TempDir()
	write := func(file string, doc any) string {
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, file)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	vars := map[string]any{variable: read("variables.tf.json")["variable"][variable]}
	write("main.tf.json", map[string]any{"variable": vars, "resource": map[string]any{"terraform_data": map[string]any{name: resource}}})
	runTerraform(t, tf, dir, "init", "-input=false", "-no-color")

	// step plans with these settings, or without the variable, and applies that. It gives the summary.
	step := func(settings map[string]string) string {
		t.Helper()
		args := []string{"plan", "-input=false", "-no-color", "-out=saved"}
		if settings != nil {
			args = append(args, "-var-file="+write("settings.tfvars.json", map[string]any{variable: map[string]any{"web": settings}}))
		}
		runTerraform(t, tf, dir, args...)
		show := terraformCommand(tf, dir, "show", "-json", "saved")
		plan, err := show.Output()
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "plan.json")
		if err := os.WriteFile(file, plan, 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("bash", filepath.Join(want, "pipeline", "plan-summary.sh"), "dev", "false", file).CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if check, err := exec.Command("bash", filepath.Join(want, "pipeline", "check-deletions.sh"), "dev", file).CombinedOutput(); err != nil {
			t.Errorf("%v\n%s", err, check)
		}
		runTerraform(t, tf, dir, "apply", "-input=false", "-no-color", "saved")
		return string(out)
	}
	says := func(what, got string, wants ...string) {
		t.Helper()
		for _, w := range wants {
			if !strings.Contains(got, w) {
				t.Errorf("%s lacks %q:\n%s", what, w, got)
			}
		}
		if strings.Contains(got, "**Warning:**") {
			t.Errorf("%s: a false alarm:\n%s", what, got)
		}
	}

	odd := `"${var.x} %{ if true } \u000a"`
	first := map[string]string{"api": `"https://core.dev.example.com/v1"`, "list[0]": "1", "odd": odd}
	says("the first time", step(first), "The settings of `web` change:", "- added `api`: `\"https://core.dev.example.com/v1\"`\n", "- added `odd`: `"+odd+"`\n")
	says("the same again", step(first), "No changes.")
	says("others", step(map[string]string{"api": `"https://core.dev.example.com/v2"`, "odd": odd, "new": "true"}),
		"Plan: 0 to add, 1 to change, 0 to destroy.", "- changed `api` from `\"https://core.dev.example.com/v1\"` to `\"https://core.dev.example.com/v2\"`\n", "- removed `list[0]`, which was `1`\n", "- added `new`: `true`\n")
	says("by hand, without them", step(nil), "- removed `new`, which was `true`\n")
	says("with them again", step(first), "- added `api`: ")
	write("main.tf.json", map[string]any{"variable": vars})
	says("the app is gone", step(nil), "The settings of `web` are not kept any more, as the definition names none.")
}
