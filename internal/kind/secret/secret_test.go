package secret

import (
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/emit"
	runtime "github.com/jarrod-lowe/rdk/internal/kind/secret/secretruntime"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

func moduleFile(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(New().ModuleFS(), name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestModuleCall(t *testing.T) {
	got, err := New().ModuleCall(map[string]any{"name": "push-key", "description": "d"})
	if diff := cmp.Diff(map[string]any{"description": "d"}, got); diff != "" || err != nil {
		t.Errorf("%v\n%s", err, diff)
	}
	got, err = New().ModuleCall(map[string]any{"name": "push-key", "description": "d", "deletion_protection": false})
	if diff := cmp.Diff(map[string]any{"description": "d", "deletion_protection": false}, got); diff != "" || err != nil {
		t.Errorf("%v\n%s", err, diff)
	}
	variables := moduleFile(t, "variables.tf")
	for _, in := range append(New().NameInputs(), slices.Collect(maps.Keys(got))...) {
		if !strings.Contains(variables, `variable "`+in+`"`) {
			t.Errorf("the module has no input %s", in)
		}
	}
	if !defaultProtection || !strings.Contains(variables, "default     = true") {
		t.Error("the module's default and the schema's are not the same")
	}
}

// A value that Terraform sets would be in its state, and the apply role may not change what would
// take UpdateSecret or a policy of the secret's own.
func TestTheModuleNeverHasAValue(t *testing.T) {
	text := ""
	for _, name := range []string{"main.tf", "variables.tf", "outputs.tf"} {
		text += moduleFile(t, name)
	}
	for _, bad := range []string{"secret_string", "secret_binary", "aws_secretsmanager_secret_version", "aws_secretsmanager_secret_policy", "aws_secretsmanager_secret_rotation", "\n  description = ", "\n  kms_key_id", "\n  policy "} {
		if strings.Contains(strings.ReplaceAll(text, "  description = \"", ""), bad) {
			t.Errorf("the module has %q", strings.TrimSpace(bad))
		}
	}
	if !strings.Contains(text, "recovery_window_in_days = 30") {
		t.Error("AWS does not keep a deleted secret for 30 days")
	}
}

func TestNameNeeds(t *testing.T) {
	needs, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) != 1 || needs[0].Input != New().NameInputs()[0] || needs[0].Shape.Style != naming.Flat || needs[0].Shape.MaxLength != 512 || needs[0].Namespace != "aws/secretsmanager-secret/123456789012/ap-southeast-2" {
		t.Errorf("%+v", needs)
	}
	if _, err := New().NameNeeds(nil, naming.Environment{}); err == nil {
		t.Error("an environment without an account is taken")
	}
}

func TestWhatAConnectionGives(t *testing.T) {
	effects, err := New().Effects("push-key", nil, nil, []string{"acme-dev-push-key", "acme-prod-push-key"}, []offer.Capability{offer.Principal, offer.KeyValue, offer.Secret})
	if err != nil || len(effects) != 2 {
		t.Fatalf("%v, %v", effects, err)
	}
	p, ok := effects[0].Policy()
	if !ok || p.Effect != "Allow" || !slices.Equal(p.Actions, []string{"secretsmanager:GetSecretValue"}) || len(p.Resources) != 1 {
		t.Errorf("%+v", p)
	}
	if output, suffix, ref := p.Resources[0].Ref(); !ref || output != "arn" || suffix != "" {
		t.Errorf("it is on %+v", p.Resources[0])
	}
	if len(p.Condition) != 1 || p.Condition[0].Name != "StringEquals" || p.Condition[0].Keys[0].Name != "secretsmanager:VersionStage" ||
		!slices.Equal(p.Condition[0].Keys[0].Values, []string{runtime.Current, runtime.Previous}) {
		t.Errorf("it is held to %+v", p.Condition)
	}
	pair, ok := effects[1].Pair()
	least, _ := pair.ValueLength.Min()
	most, known := pair.ValueLength.Max()
	arn := len("arn:aws:secretsmanager:ap-southeast-2:123456789012:secret:acme-prod-push-key-AbCdEf")
	if !ok || pair.Key != "secret_arn" || !known || least > arn-1 || most < arn {
		t.Errorf("%+v, from %d to %d", pair, least, most)
	}
	effects, _ = New().Effects("push-key", nil, nil, []string{""}, nil)
	pair, _ = effects[1].Pair()
	if _, known := pair.ValueLength.Max(); known {
		t.Error("the length is known although the name is not")
	}
	for _, e := range effects {
		if err := e.Valid(); err != nil {
			t.Error(err)
		}
	}
}

type files map[string]string

func (f files) Managed(p string, b []byte) error        { f[p] = string(b); return nil }
func (f files) Shared(p string, b []byte) error         { f[p] = string(b); return nil }
func (f files) Seed(p string, _ []byte) error           { f["seed "+p] = ""; return nil }
func (f files) SeedExecutable(p string, _ []byte) error { return f.Seed(p, nil) }
func (f files) SeedDir(p string, _ map[string][]byte) error {
	return f.Seed(p, nil)
}

func TestTheCodeOfAFunction(t *testing.T) {
	targets := []emit.Connected{
		{Target: "old-key", Attrs: map[string]any{"description": "Was used\nbefore"}},
		{Target: "push-key", Attrs: map[string]any{"description": "Signs"}},
	}
	for name, limited := range map[string]bool{"its own credentials": false, "limits": true} {
		out := files{}
		if err := New().GenerateForConsumer("notify", targets, emit.Context{ModulePath: "example.com/x", Limited: map[string]bool{"notify": limited}}, out); err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(out)); !slices.Equal(got, []string{"lambda/notify/secrets/secrets.go", "secret/own.go", "secret/secret.go", "secret/value.go"}) {
			t.Errorf("%s: %v", name, got)
		}
		text := out["lambda/notify/secrets/secrets.go"]
		open := map[bool]string{false: "secret.Own", true: "lambdalimits.NewSecretRead"}[limited]
		for _, want := range []string{
			`secret.New("push-key", "PUSH_KEY_SECRET_ARN", ` + open + `)`,
			"func PushKey(ctx context.Context) (secret.Values, error)",
			"// OldKey reads the secret old-key: Was used before\n",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q is not in\n%s", name, want, text)
			}
		}
		if strings.Contains(text, "secret.Own") == limited {
			t.Errorf("%s: %s", name, text)
		}
		if out["secret/secret.go"] != string(must(fs.ReadFile(runtimeFS, path.Join(runtimeSource, "secret.go")))) {
			t.Error("the runtime is not shipped as it is")
		}
	}
	if err := New().GenerateForConsumer("notify", targets, emit.Context{}, files{}); err == nil {
		t.Error("code without a module path")
	}
	for _, r := range New().ConsumerGoRequires() {
		if r.Version == "" {
			t.Errorf("no version for %s", r.Path)
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
