package apply

import (
	"maps"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const (
	configPath   = "rdk/config.yaml"
	demoJSONPath = "rdk-managed/deployments/github.com/acme-org/demo.json"
	copyPath     = "rdk/deployments/github.com/someone/demo.yaml"
)

// copyDeployment is that of a copy of the repository, with accounts of its own.
const copyDeployment = `github:
  repository_id: "222"
  owner_id: "333"
aws:
  accounts:
    dev-account: "200000000001"
    prod-account: "200000000002"
environments:
  dev: {region: eu-west-2}
  prod: {region: eu-west-2, reviewers: [bob]}
`

func applyMoves(m *repofs.Mem, allow bool) (Result, error) {
	return run(m, Options{Version: "v0.2.0", AllowRenames: allow}, connect.Resolve, naming.Default{}, outsideSet{}.spec())
}

// movesRepo has been applied, with the environments dev and prod.
func movesRepo(t *testing.T) *repofs.Mem {
	t.Helper()
	m := repoOf(t, map[string]string{
		"rdk/dev.yaml":  envYAML("dev", "development", "dev-account"),
		"rdk/prod.yaml": envYAML("prod", "production", "prod-account"),
	})
	if _, err := applyMoves(m, false); err != nil {
		t.Fatal(err)
	}
	return m
}

func edit(t *testing.T, m *repofs.Mem, file, old, now string) {
	t.Helper()
	text := string(m.Files()[file])
	if !strings.Contains(text, old) {
		t.Fatalf("%s has no %q:\n%s", file, old, text)
	}
	m.Files()[file] = []byte(strings.ReplaceAll(text, old, now))
}

func snapshot(m *repofs.Mem) map[string]string {
	out := map[string]string{}
	for p, b := range m.Files() {
		out[p] = string(b)
	}
	return out
}

func TestApplyRefusesToLeaveEverythingBehind(t *testing.T) {
	rename := func(t *testing.T, m *repofs.Mem) { edit(t, m, configPath, "name: demo", "name: store") }
	renameDev := func(t *testing.T, m *repofs.Mem) {
		edit(t, m, "rdk/dev.yaml", "name: dev\n", "name: test\n")
		edit(t, m, demoDeploymentPath, "  dev:", "  test:")
	}
	tests := []struct {
		name   string
		change func(t *testing.T, m *repofs.Mem)
		codes  []string // none: it is not refused
		want   []string // in the messages
	}{
		{"nothing", func(*testing.T, *repofs.Mem) {}, nil, nil},
		{"the project's name", rename, []string{diag.CodeProjectRenamed},
			[]string{`from "demo" to "store"`, "everything in dev, prod "}},
		{"an environment's name", renameDev, nil, nil},
		{"both", func(t *testing.T, m *repofs.Mem) { rename(t, m); renameDev(t, m) },
			[]string{diag.CodeProjectRenamed}, []string{"everything in dev, prod "}},
		{"the project's name, and an environment removed", func(t *testing.T, m *repofs.Mem) {
			rename(t, m)
			delete(m.Files(), "rdk/prod.yaml")
			m.Files()[demoDeploymentPath] = []byte("github:\n  repository_id: \"1508062318\"\n  owner_id: \"41766555\"\naws:\n  accounts:\n    dev-account: \"100000000001\"\nenvironments:\n  dev: {region: ap-southeast-2}\n")
		}, []string{diag.CodeProjectRenamed}, nil},
		{"an account's number", func(t *testing.T, m *repofs.Mem) {
			edit(t, m, demoDeploymentPath, "100000000001", "100000000009")
		}, []string{diag.CodeEnvironmentMoved}, []string{`"dev"`, "account number"}},
		{"an account's name only", func(t *testing.T, m *repofs.Mem) {
			edit(t, m, "rdk/dev.yaml", "dev-account", "other-account")
			edit(t, m, demoDeploymentPath, "dev-account", "other-account")
		}, nil, nil},
		{"the regions", func(t *testing.T, m *repofs.Mem) {
			edit(t, m, demoDeploymentPath, "ap-southeast-2", "eu-west-2")
		}, []string{diag.CodeEnvironmentMoved, diag.CodeEnvironmentMoved}, []string{`from "ap-southeast-2" to "eu-west-2"`}},
		{"the state prefix", func(t *testing.T, m *repofs.Mem) {
			edit(t, m, demoDeploymentPath, "aws:\n", "aws:\n  state_prefix: other-state\n")
		}, []string{diag.CodeEnvironmentMoved, diag.CodeEnvironmentMoved}, []string{`from "rdk-terraform-state" to "other-state"`}},
		{"the repository's name, and the project's", func(t *testing.T, m *repofs.Mem) {
			rename(t, m)
			m.Files()["rdk/deployments/github.com/acme-org/store.yaml"] = m.Files()[demoDeploymentPath]
			delete(m.Files(), demoDeploymentPath)
		}, []string{diag.CodeProjectRenamed}, nil},
		{"the repository's name only", func(t *testing.T, m *repofs.Mem) {
			m.Files()["rdk/deployments/github.com/acme-org/store.yaml"] = m.Files()[demoDeploymentPath]
			delete(m.Files(), demoDeploymentPath)
		}, nil, nil},
		{"another deployment added", func(t *testing.T, m *repofs.Mem) {
			m.Files()[copyPath] = []byte(copyDeployment)
		}, nil, nil},
		{"the project's name, with nothing left of the last apply", func(t *testing.T, m *repofs.Mem) {
			rename(t, m)
			maps.DeleteFunc(m.Files(), func(p string, _ []byte) bool { return strings.HasPrefix(p, ManagedDir+"/") })
		}, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := movesRepo(t)
			tt.change(t, m)
			before := snapshot(m)
			for range 2 { // a refusal does not make the next one pass
				_, err := applyMoves(m, false)
				if tt.codes == nil {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				wantCodes(t, err, tt.codes...)
				for _, want := range append(tt.want, "--allow-renames", "Nothing was written") {
					if !strings.Contains(diagText(err), want) {
						t.Errorf("the refusal lacks %q:\n%s", want, diagText(err))
					}
				}
				if diff := cmp.Diff(before, snapshot(m)); diff != "" {
					t.Fatalf("a refused apply changed files:\n%s", diff)
				}
			}
			if _, err := applyMoves(m, true); err != nil {
				t.Fatal(err)
			}
			if _, err := applyMoves(m, false); err != nil {
				t.Errorf("the flag is needed again: %v", err)
			}
		})
	}
}

// Each deployment is compared with its own last output.
func TestApplyRefusesAMoveInOneOfSeveralDeployments(t *testing.T) {
	m := movesRepo(t)
	m.Files()[copyPath] = []byte(copyDeployment)
	if _, err := applyMoves(m, false); err != nil {
		t.Fatal(err)
	}
	edit(t, m, copyPath, "dev: {region: eu-west-2}", "dev: {region: us-east-1}")
	_, err := applyMoves(m, false)
	wantCodes(t, err, diag.CodeEnvironmentMoved)
	if !strings.Contains(diagText(err), `"dev"`) {
		t.Error(diagText(err))
	}
	edit(t, m, configPath, "name: demo", "name: store")
	_, err = applyMoves(m, false)
	wantCodes(t, err, diag.CodeProjectRenamed, diag.CodeEnvironmentMoved)
}

// The number did not change here: the definition names another account. It is said once,
// however many deployments there are.
func TestApplyRefusesAnotherAccountAndNamesTheDefinition(t *testing.T) {
	m := movesRepo(t)
	m.Files()[copyPath] = []byte(copyDeployment)
	if _, err := applyMoves(m, false); err != nil {
		t.Fatal(err)
	}
	edit(t, m, "rdk/dev.yaml", "dev-account", "swap")
	edit(t, m, "rdk/prod.yaml", "prod-account", "dev-account")
	edit(t, m, "rdk/dev.yaml", "swap", "prod-account")
	_, err := applyMoves(m, false)
	wantCodes(t, err, diag.CodeEnvironmentMoved, diag.CodeEnvironmentMoved)
	for _, want := range []string{`dev.yaml: the environment "dev" `, `it now uses the account "prod-account"`, `prod.yaml: the environment "prod" `} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "number changed") {
		t.Error(err)
	}
}

func TestApplyRenamesFreelyWithoutEnvironments(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/photos.yaml": photosYAML})
	if _, err := applyMoves(m, false); err != nil {
		t.Fatal(err)
	}
	edit(t, m, configPath, "name: demo", "name: store")
	if _, err := applyMoves(m, false); err != nil {
		t.Fatal(err)
	}
}

func TestApplySaysThatItCouldNotLookForMoves(t *testing.T) {
	for name, tt := range map[string]struct {
		content string
		warned  bool
	}{
		"a merge conflict":     {"<<<<<<< HEAD\n{}\n", true},
		"another shape":        {`{"environments": []}`, true},
		"none of the settings": {`{"environments": {"dev": {}}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			m := movesRepo(t)
			edit(t, m, configPath, "name: demo", "name: store")
			m.Files()[demoJSONPath] = []byte(tt.content)
			res, err := applyMoves(m, false)
			if err != nil {
				t.Fatal(err)
			}
			warned := false
			for _, w := range res.Warnings {
				warned = warned || w.Code == diag.CodeMovesUnchecked && w.File == demoJSONPath
			}
			if warned != tt.warned {
				t.Errorf("warned = %v: %+v", warned, res.Warnings)
			}
		})
	}
}

// Going back to an older rdk is another question than leaving things behind.
func TestTheTwoFlagsAreApart(t *testing.T) {
	m := movesRepo(t)
	edit(t, m, configPath, "name: demo", "name: store")
	for _, tt := range []struct {
		older, renames bool
		want           string
	}{
		{false, false, diag.CodeOlderRdk},
		{false, true, diag.CodeOlderRdk},
		{true, false, diag.CodeProjectRenamed},
		{true, true, ""},
	} {
		_, err := run(m, Options{Version: "v0.1.0", AllowOlder: tt.older, AllowRenames: tt.renames}, connect.Resolve, naming.Default{}, outsideSet{}.spec())
		if tt.want == "" {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		wantCodes(t, err, tt.want)
	}
}
