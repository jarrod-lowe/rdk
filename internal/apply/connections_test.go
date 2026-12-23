package apply

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const (
	photosYAML = "kind: s3-bucket\nname: photos\ndescription: Photos\n"
	goModText  = "module github.com/acme/svc\n\ngo 1.24\n"
)

func lambdaWith(connections string) string { return lambdaYAML + connections }

// repoOf seeds a repo from rdk/<name> -> body, plus the config definition.
func repoOf(t *testing.T, files map[string]string) *repofs.Mem {
	t.Helper()
	m := repofs.NewMem()
	// A repository, so environments are allowed; a test of the missing one
	// supplies its own config.
	if _, ok := files["rdk/config.yaml"]; !ok {
		files["rdk/config.yaml"] = "kind: config\nname: demo\nrepository: acme-org/demo\nrepository_id: \"1508062318\"\nrepository_owner_id: \"41766555\"\n"
	}
	for name, body := range files {
		if err := m.Seed(name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// codesOf lists the code of every diagnostic joined into err.
func codesOf(err error) []string {
	var out []string
	var walk func(error)
	walk = func(e error) {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, x := range j.Unwrap() {
				walk(x)
			}
			return
		}
		var d *diag.Error
		if errors.As(e, &d) {
			out = append(out, d.Code)
		}
	}
	if err != nil {
		walk(err)
	}
	return out
}

func wantCodes(t *testing.T, err error, want ...string) {
	t.Helper()
	got := codesOf(err)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("codes = %v, want %v (err: %v)", got, want, err)
	}
}

func TestRunConnectsALambdaToABucket(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaWith("connections:\n  photos: [{ profile: read-only }]\n"),
		"rdk/photos.yaml":      photosYAML,
		"go.mod":               goModText,
	})
	if _, err := Run(m, "v"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	b, err := m.ReadFile("rdk-managed/terraform/main.tf.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Module map[string]map[string]any `json:"module"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	call := doc.Module["thumbnailer"]
	vals, _ := call["connection_values"].(map[string]any)
	if vals["PHOTOS_BUCKET_NAME"] != "${module.photos.name}" || vals["PHOTOS_BUCKET_ARN"] != "${module.photos.arn}" {
		t.Errorf("connection_values = %v", call["connection_values"])
	}
	stmts, _ := json.Marshal(call["policy_statements"])
	if !strings.Contains(string(stmts), "${module.photos.arn}/*") {
		t.Errorf("policy_statements = %s", stmts)
	}
	if _, has := doc.Module["photos"]["policy_statements"]; has {
		t.Error("the bucket's module call carries policy_statements")
	}
}

func TestRunReportsABrokenDefinitionBeforeAConnectionError(t *testing.T) {
	broken := strings.Replace(lambdaWith("connections:\n  nowhere: [{}]\n"), "name: thumbnailer", "name: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 1)
	_, err := Run(repoOf(t, map[string]string{"rdk/thumbnailer.yaml": broken}), "v")
	wantCodes(t, err, diag.CodeBadLambdaName)
}

func TestRunReportsAConnectionErrorBeforeAMissingGoMod(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/thumbnailer.yaml": lambdaWith("connections:\n  nowhere: [{}]\n")})
	_, err := Run(m, "v")
	wantCodes(t, err, diag.CodeConnectionTargetUnknown)
}

func TestRunPublishesNothingOnConnectionErrors(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaWith("connections:\n  nowhere: [{}]\n"),
		"go.mod":               goModText,
	})
	if _, err := Run(m, "v"); err == nil {
		t.Fatal("want an error")
	}
	for _, p := range []string{ManagedDir, "handlers"} {
		if _, err := m.ReadDir(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s exists after a failed apply (err %v)", p, err)
		}
	}
}

func TestRunReportsEveryConnectionError(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaWith("connections:\n  nowhere: [{}]\n  other: [{}]\n"),
		"rdk/other.yaml":       lambdaYAMLNamed("other"),
		"go.mod":               goModText,
	})
	_, err := Run(m, "v")
	wantCodes(t, err, diag.CodeConnectionTargetUnknown, diag.CodeConnectionTargetNoOffer)
}

func lambdaYAMLNamed(name string) string {
	return strings.Replace(lambdaYAML, "name: thumbnailer", "name: "+name, 1)
}

func TestRunRejectsConnectionsOnAKindThatDoesNotAcceptThem(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/photos.yaml": photosYAML + "connections:\n  other: [{}]\n",
	})
	_, err := Run(m, "v")
	wantCodes(t, err, diag.CodeConnectionsNotAccepted)
}

func TestRunRejectsAConnectionToALambda(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaWith("connections:\n  other: [{}]\n"),
		"rdk/other.yaml":       lambdaYAMLNamed("other"),
		"go.mod":               goModText,
	})
	_, err := Run(m, "v")
	wantCodes(t, err, diag.CodeConnectionTargetNoOffer)
}

// A join of connection errors must keep every diagnostic when the interrupted
// swap notice is added.
func TestRunKeepsEveryConnectionErrorWhenASwapWasInterrupted(t *testing.T) {
	store, root := setupRepo(t)
	if _, err := Run(store, "v"); err != nil {
		t.Fatal(err)
	}
	simulateInterruptedSwap(t, root)
	for name, body := range map[string]string{
		"thumbnailer.yaml": lambdaWith("connections:\n  nowhere: [{}]\n  elsewhere: [{}]\n"),
	} {
		if err := os.WriteFile(filepath.Join(root, "rdk", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Run(store, "v")
	wantCodes(t, err, diag.CodeConnectionTargetUnknown, diag.CodeConnectionTargetUnknown)
	for _, e := range err.(interface{ Unwrap() []error }).Unwrap() {
		var d *diag.Error
		if !errors.As(e, &d) || !strings.Contains(d.Hint, repofs.ScratchDir+"/old") {
			t.Errorf("member %v lacks the interrupted-swap hint", e)
		}
	}
}

// A name outside the resource-name rule never reaches the resolver: parse
// refuses it at the front door, so no key such as CAFÉ_BUCKET_NAME can be
// built from it. (The resolver's own key check is tested with a fake offer in
// package connect.)
func TestRunRefusesANonLatinTargetNameBeforeBuildingKeys(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaWith("connections:\n  photos: [{}]\n"),
		"rdk/café.yaml":        "kind: s3-bucket\nname: café\ndescription: d\n",
		"go.mod":               goModText,
	})
	_, err := Run(m, "v")
	wantCodes(t, err, diag.CodeFieldNotIdentifier)
}

// A warning from a consumer kind (a size that cannot be fully checked) must
// reach the CLI as one of Result.Warnings, alongside the successful apply.
func TestRunReturnsConnectionWarningsAndStillApplies(t *testing.T) {
	m := repoOf(t, map[string]string{
		"rdk/thumbnailer.yaml": lambdaWith("connections:\n  photos: [{ profile: read-only }]\n"),
		"rdk/photos.yaml":      photosYAML,
		"rdk/dev.yaml":         envYAML("dev", "development", "123456789012"),
		"go.mod":               goModText,
	})
	warn := diag.Diagnostic{Code: diag.CodeEnvironmentSizeUnchecked, File: "rdk/thumbnailer.yaml", Field: "connections", Summary: "cannot tell"}
	res, err := run(m, "v", func(defs []parse.Definition, names connect.Names) (connect.Graph, []diag.Diagnostic) {
		g, ds := connect.Resolve(defs, names)
		return g, append(ds, warn)
	}, naming.Default{}, nil, defaultOutside())
	if err != nil {
		t.Fatalf("a warning must not fail the apply: %v", err)
	}
	var found bool
	for _, w := range res.Warnings {
		if w.Code == diag.CodeEnvironmentSizeUnchecked && w.Summary == "cannot tell" {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %+v, want the connection warning", res.Warnings)
	}
	if _, err := m.ReadFile("rdk-managed/terraform/main.tf.json"); err != nil {
		t.Errorf("the tree was not written: %v", err)
	}
}

func TestRunStillFailsOnAConnectionErrorBesideAWarning(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/thumbnailer.yaml": lambdaWith("connections:\n  nowhere: [{}]\n"), "go.mod": goModText})
	_, err := run(m, "v", func(defs []parse.Definition, names connect.Names) (connect.Graph, []diag.Diagnostic) {
		g, ds := connect.Resolve(defs, names)
		return g, append(ds, diag.Diagnostic{Code: diag.CodeEnvironmentSizeUnchecked, Summary: "w"})
	}, naming.Default{}, nil, defaultOutside())
	wantCodes(t, err, diag.CodeConnectionTargetUnknown)
}

// An existing config with a project name over the 20 character cap fails the
// apply with a message that names the field, the length and the limit.
func TestRunRejectsAProjectNameOverTwentyCharacters(t *testing.T) {
	m := repofs.NewMem()
	if err := m.Seed("rdk/config.yaml", []byte("kind: config\nname: "+strings.Repeat("a", 21)+"\n")); err != nil {
		t.Fatal(err)
	}
	_, err := Run(m, "v")
	wantCodes(t, err, diag.CodeStringTooLong)
	if !strings.Contains(err.Error(), "21") || !strings.Contains(err.Error(), "limit is 20") || !strings.Contains(err.Error(), "config.yaml") {
		t.Errorf("message = %v", err)
	}
}
