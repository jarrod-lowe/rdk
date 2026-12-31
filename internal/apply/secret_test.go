package apply

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const secretYAML = "kind: secret\nname: push-key\ndescription: Signs the notifications\n"

func secretFiles(more map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/push-key.yaml": secretYAML,
		"rdk/notify.yaml": lambdaYAMLNamed("notify") + "connections: { push-key: [{}] }\n"}
	maps.Copy(files, more)
	return files
}

func TestASecret(t *testing.T) {
	m := repoOf(t, secretFiles(map[string]string{
		"rdk/other.yaml": lambdaYAMLNamed("other"),
		"rdk/dev.yaml":   envYAML("dev", "dev", "dev"),
	}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "push-key")); !strings.Contains(got, "description:Signs the notifications") {
		t.Error(got)
	}
	got := fmt.Sprint(moduleInputs(t, m.ReadFile, "notify"))
	for _, want := range []string{"PUSH_KEY_SECRET_ARN:${module.push-key.arn}", "secretsmanager:GetSecretValue", "secretsmanager:VersionStage", "AWSCURRENT", "AWSPREVIOUS"} {
		if !strings.Contains(got, want) {
			t.Errorf("the function has no %s: %s", want, got)
		}
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "other")); strings.Contains(got, "secretsmanager") || strings.Contains(got, "PUSH_KEY") {
		t.Errorf("a function with no connection has %s", got)
	}
	for name, want := range map[string]string{
		"rdk-managed/lambda/notify/secrets/secrets.go": `secret.New("push-key", "PUSH_KEY_SECRET_ARN", secret.Own)`,
		"rdk-managed/secret/secret.go":                 "package secret",
		"rdk-managed/README.md":                        "secrets.PushKey(ctx)",
	} {
		if b, err := m.ReadFile(name); err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s has no %s (%v)", name, want, err)
		}
	}
	for _, name := range []string{"rdk-managed/lambda/other/secrets/secrets.go", "rdk-managed/lambdalimits/secrets.go"} {
		if _, err := m.ReadFile(name); err == nil {
			t.Errorf("%s is there", name)
		}
	}
}

// Only a project with a function that reads a secret needs the client of Secrets Manager.
func TestASecretsModules(t *testing.T) {
	const client = "github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	needs := func(files map[string]string) bool {
		files["go.mod"] = "module example.com/x\n\ngo 1.24\n"
		res, err := Run(repoOf(t, files), "v")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(fmt.Sprint(res), client)
	}
	if !needs(secretFiles(nil)) {
		t.Error("the modules are not asked for")
	}
	if needs(secretFiles(map[string]string{"rdk/notify.yaml": lambdaYAMLNamed("notify")})) {
		t.Error("they are asked for although no function reads the secret")
	}
}

func TestWhoCannotHaveASecret(t *testing.T) {
	for name, tt := range map[string]struct {
		files             map[string]string
		code, field, hint string
	}{
		"a module of the user's": {map[string]string{"rdk/nightly.yaml": rawText + "connections:\n  push-key: [{}]\n"},
			diag.CodeConnectionCapabilityMissing, "connections.push-key", "connect a lambda"},
		"tests of a deployment": {map[string]string{"rdk/smoke.yaml": "kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { push-key: [{}] }\n"},
			diag.CodeConnectionTargetRefused, "", ""},
		"another project": {map[string]string{"rdk/entry-points.yaml": "kind: published-addresses\nname: entry-points\ndescription: d\naddresses:\n  key: { target: push-key }\n"},
			diag.CodeAddressTargetUnsupported, "", ""},
		"an input of a module": {map[string]string{"rdk/nightly.yaml": rawText + "inputs:\n  key: { ref: push-key.arn }\n"},
			diag.CodeReferenceOutputUnknown, "", "no outputs"},
		"two of one name in Go": {map[string]string{"rdk/key.yaml": strings.Replace(secretYAML, "push-key", "push--key", 1),
			"rdk/notify.yaml": lambdaYAMLNamed("notify") + "connections: { push-key: [{}], push--key: [{}] }\n"},
			diag.CodeSecretNameClash, "connections.push-key", "more than dashes"},
		"a setting": {map[string]string{"rdk/notify.yaml": lambdaYAMLNamed("notify") + "connections: { push-key: [{ profile: write }] }\n"},
			"", "", ""},
	} {
		_, err := Run(repoOf(t, secretFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || tt.code != "" && d.Code != tt.code || tt.field != "" && !strings.HasPrefix(d.Field, tt.field) || !strings.Contains(d.Hint, tt.hint) {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// A function with limits reads a secret too, by the credentials that its limits never give out.
func TestASecretOfAFunctionWithLimits(t *testing.T) {
	run := func(allow string) (*repofs.Mem, error) {
		m := limitedRepo(t, map[string]string{"rdk/dev.yaml": devYAML, "rdk/push-key.yaml": secretYAML,
			"rdk/files.yaml": strings.Replace(limitedYAML, "  photos: [{}]\n", "  photos: [{}]\n  push-key: [{}]\n", 1) + allow})
		_, err := applyLimits(m)
		return m, err
	}
	m, err := run("")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"rdk-managed/lambda/files/secrets/secrets.go": `secret.New("push-key", "PUSH_KEY_SECRET_ARN", lambdalimits.NewSecretRead)`,
		"rdk-managed/lambdalimits/secrets.go":         "func NewSecretRead()",
	} {
		if b, err := m.ReadFile(name); err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s has no %s (%v)", name, want, err)
		}
	}
	if b, _ := m.ReadFile("rdk-managed/lambda/files/limits/limits.go"); strings.Contains(string(b), "secretsmanager") {
		t.Errorf("the credentials of a limit may read a secret:\n%s", b)
	}
	_, err = run("      push-key: [{}]\n")
	wantCodes(t, err, diag.CodeLimitTargetCannotNarrow)
	if !strings.Contains(err.Error(), "the same for all callers") {
		t.Error(err)
	}
}
