package apply

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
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
	files["rdk/config.yaml"] = "kind: config\nname: demo\n"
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
