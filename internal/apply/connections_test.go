package apply

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// repoOf seeds a repo from rdk/<name> -> body, plus the config definition and,
// when the files define environments and give no deployment file of their own,
// a deployment file for acme-org/demo that supplies each environment's
// account number (a distinct one for each account name) and region.
func repoOf(t *testing.T, files map[string]string) *repofs.Mem {
	t.Helper()
	m := repofs.NewMem()
	if _, ok := files["rdk/config.yaml"]; !ok {
		files["rdk/config.yaml"] = "kind: config\nname: demo\n"
	}
	// noDeployment, as a key, asks for no deployment file at all.
	_, own := files[noDeployment]
	delete(files, noDeployment)
	for name := range files {
		own = own || strings.HasPrefix(name, "rdk/deployments/")
	}
	if text, ok := deploymentFor(files); ok && !own {
		files[demoDeploymentPath] = text
	}
	for name, body := range files {
		if err := m.Seed(name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// noDeployment is the key that tells repoOf not to make a deployment file.
const noDeployment = "no deployment file"

// demoDeploymentPath is where repoOf puts the deployment it makes.
const demoDeploymentPath = "rdk/deployments/github.com/acme-org/demo.yaml"

var (
	envNameRE    = regexp.MustCompile(`(?m)^name:\s*(\S+)`)
	envAccountRE = regexp.MustCompile(`(?m)^account:\s*"?([^"\s]+)"?`)
)

// deploymentFor writes a deployment file for the environments among files:
// each in ap-southeast-2, each account name with a number of its own.
func deploymentFor(files map[string]string) (string, bool) {
	envs := map[string]string{} // environment name -> account name
	for name, body := range files {
		if !strings.HasPrefix(name, "rdk/") || strings.Count(name, "/") != 1 || !strings.Contains(body, "kind: environment") {
			continue
		}
		n, a := envNameRE.FindStringSubmatch(body), envAccountRE.FindStringSubmatch(body)
		if n != nil && a != nil {
			envs[n[1]] = a[1]
		}
	}
	if len(envs) == 0 {
		return "", false
	}
	accounts := map[string]string{}
	for _, a := range envs {
		accounts[a] = ""
	}
	var b strings.Builder
	b.WriteString("github:\n  repository_id: \"1508062318\"\n  owner_id: \"41766555\"\naws:\n  accounts:\n")
	for i, a := range slices.Sorted(maps.Keys(accounts)) {
		fmt.Fprintf(&b, "    %s: \"%012d\"\n", a, 100000000001+i)
	}
	b.WriteString("environments:\n")
	for _, e := range slices.Sorted(maps.Keys(envs)) {
		fmt.Fprintf(&b, "  %s: {region: ap-southeast-2, alarm_topic: \"arn:aws:sns:ap-southeast-2:100000000001:on-call\"}\n", e)
	}
	return b.String(), true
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
		"rdk/thumbnailer.yaml": lambdaWith("connections:\n  nowhere: [{}]\n  dev: [{}]\n"),
		"rdk/dev.yaml":         devYAML,
		"go.mod":               goModText,
	})
	_, err := Run(m, "v")
	wantCodes(t, err, diag.CodeConnectionTargetNoOffer, diag.CodeConnectionTargetUnknown)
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
	wantCodes(t, err, diag.CodeConnectionCapabilityMissing)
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
		"rdk/dev.yaml":         envYAML("dev", "dev", "workloads-dev"),
		"go.mod":               goModText,
	})
	warn := diag.Diagnostic{Code: diag.CodeEnvironmentSizeUnchecked, File: "rdk/thumbnailer.yaml", Field: "connections", Summary: "cannot tell"}
	res, err := run(m, Options{Version: "v"}, func(defs []parse.Definition, names connect.Names) (connect.Graph, []diag.Diagnostic) {
		g, ds := connect.Resolve(defs, names)
		return g, append(ds, warn)
	}, naming.Default{}, defaultOutside())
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
	_, err := run(m, Options{Version: "v"}, func(defs []parse.Definition, names connect.Names) (connect.Graph, []diag.Diagnostic) {
		g, ds := connect.Resolve(defs, names)
		return g, append(ds, diag.Diagnostic{Code: diag.CodeEnvironmentSizeUnchecked, Summary: "w"})
	}, naming.Default{}, defaultOutside())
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

// The checks of a function's own variables, from the file to the diagnostic.
func TestRunChecksAFunctionsVariables(t *testing.T) {
	for _, c := range []struct{ name, body, code, field string }{
		{"too short", "variables: { A: x }\n", diag.CodeFieldBadFormat, "variables.A"},
		{"a dash", "variables: { PAGE-SIZE: 50 }\n", diag.CodeFieldBadFormat, "variables.PAGE-SIZE"},
		{"a fraction", "variables: { RATE: 1.5 }\n", diag.CodeFieldNotScalar, "variables.RATE"},
		{"a template", "variables: { URL: \"${x}\" }\n", diag.CodeTemplateSyntax, "variables.URL"},
		{"reserved", "variables: { AWS_REGION: x }\n", diag.CodeReservedName, "variables.AWS_REGION"},
		{"a fraction, by type", "variables: { RATE: { default: 1, prod: 1.5 } }\n", diag.CodeFieldNotScalar, "variables.RATE.prod"},
		{"a template, by type", "variables: { URL: { default: \"${x}\" } }\n", diag.CodeTemplateSyntax, "variables.URL.default"},
		{"an empty mapping", "variables: { URL: {} }\n", diag.CodeEnvironmentValueMissing, "variables.URL"},
		{"not a type", "variables: { URL: { default: x, live: y } }\n", diag.CodeEnvironmentTypeUnknown, "variables.URL.live"},
		{"too large in one type", "variables: { BIG: { default: x, prod: " + strings.Repeat("v", 4094) + " } }\n", diag.CodeEnvironmentTooLarge, "variables"},
		{"a connection's, by type", "variables: { PHOTOS_BUCKET_NAME: { default: x } }\nconnections:\n  photos: [{}]\n", diag.CodeConnectionKeyCollision, "variables.PHOTOS_BUCKET_NAME"},
		{"a mapping where there is none", "timeout_seconds: { default: 5 }\n", diag.CodeFieldNotInt, "timeout_seconds"},
		{"no connections", "variables: { BIG: " + strings.Repeat("v", 4094) + " }\n", diag.CodeEnvironmentTooLarge, "variables"},
		{"a connection's", "variables: { PHOTOS_BUCKET_NAME: x }\nconnections:\n  photos: [{}]\n", diag.CodeConnectionKeyCollision, "variables.PHOTOS_BUCKET_NAME"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Run(repoOf(t, map[string]string{"go.mod": goModText, "rdk/photos.yaml": photosYAML, "rdk/thumbnailer.yaml": lambdaWith(c.body)}), "v1")
			wantCodes(t, err, c.code)
			var de *diag.Error
			if !errors.As(err, &de) || de.Field != c.field || !strings.HasSuffix(de.File, "thumbnailer.yaml") {
				t.Errorf("err = %+v, want field %s", err, c.field)
			}
		})
	}
}
