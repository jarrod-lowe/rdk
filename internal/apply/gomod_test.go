package apply

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

func memRepo(t *testing.T) *repofs.Mem {
	t.Helper()
	m := repofs.NewMem()
	for name, body := range map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/assets.yaml": "kind: s3-bucket\nname: assets\ndescription: Static assets\n",
	} {
		if err := m.Seed(name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// readRecorder notes every path read, so a test can prove go.mod was not.
type readRecorder struct {
	repofs.Store
	reads []string
}

func (r *readRecorder) ReadFile(name string) ([]byte, error) {
	r.reads = append(r.reads, name)
	return r.Store.ReadFile(name)
}

func TestRunNeverReadsGoModWhenNoKindGeneratesCode(t *testing.T) {
	rec := &readRecorder{Store: memRepo(t)}
	if _, err := Run(rec, "v"); err != nil {
		t.Fatalf("apply without a go.mod failed: %v", err)
	}
	for _, p := range rec.reads {
		if p == "go.mod" {
			t.Fatal("go.mod was read though no definition generates code")
		}
	}
}

func TestGenerateContextMissingGoMod(t *testing.T) {
	_, err := generateContext(repofs.NewMem(), &lambdaDef)
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeGoModMissing {
		t.Fatalf("err = %v, want go-mod-missing", err)
	}
}

func TestGenerateContextCarriesTheModulePath(t *testing.T) {
	m := repofs.NewMem()
	if err := m.Seed("go.mod", []byte("module github.com/acme/svc\n\ngo 1.24\n")); err != nil {
		t.Fatal(err)
	}
	gctx, err := generateContext(m, &lambdaDef)
	if err != nil {
		t.Fatal(err)
	}
	if gctx.ModulePath != "github.com/acme/svc" {
		t.Errorf("ModulePath = %q", gctx.ModulePath)
	}
}

func TestGenerateContextNotNeededNeverReads(t *testing.T) {
	rec := &readRecorder{Store: repofs.NewMem()}
	gctx, err := generateContext(rec, nil)
	if err != nil || gctx.ModulePath != "" {
		t.Fatalf("got %+v, %v", gctx, err)
	}
	if len(rec.reads) != 0 {
		t.Errorf("reads = %v", rec.reads)
	}
}

var lambdaDef = parse.Definition{Kind: "lambda", Name: "thumbnailer", File: "thumbnailer.yaml"}

const lambdaYAML = "kind: lambda\nname: thumbnailer\ndescription: Makes thumbnails\ninput: { type: ResizeRequest }\noutput: { type: ResizeResult }\n"

// lambdaRepo is a repo with one real lambda definition, and a go.mod only when
// asked: the missing-go.mod paths are the interesting ones.
func lambdaRepo(t *testing.T, yaml, goMod string) *repofs.Mem {
	t.Helper()
	m := repofs.NewMem()
	files := map[string]string{"rdk/config.yaml": "kind: config\nname: demo\n", "rdk/thumbnailer.yaml": yaml}
	if goMod != "" {
		files["go.mod"] = goMod
	}
	for name, body := range files {
		if err := m.Seed(name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func TestNeedsGoModuleReturnsTheFirstCodeGeneratingDefinition(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml"},
		{Kind: "s3-bucket", Name: "assets", File: "assets.yaml"},
		{Kind: "lambda", Name: "a", File: "a.yaml"},
		{Kind: "lambda", Name: "b", File: "b.yaml"},
	}
	d, ok := needsGoModule(defs)
	if !ok || d.File != "a.yaml" {
		t.Errorf("needsGoModule = %+v, %v; want a.yaml, true", d, ok)
	}
	if _, ok := needsGoModule(defs[:2]); ok {
		t.Error("config and s3-bucket do not generate code")
	}
}

func TestRunWithoutGoModNamesTheLambdaAndPublishesNothing(t *testing.T) {
	m := lambdaRepo(t, lambdaYAML, "")
	_, err := Run(m, "v")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeGoModMissing {
		t.Fatalf("err = %v, want go-mod-missing", err)
	}
	want := "rdk/thumbnailer.yaml (kind: lambda) generates Go code, which needs go.mod's module path"
	if !strings.Contains(d.Error(), want) {
		t.Errorf("error %q does not contain %q", d.Error(), want)
	}
	if d.Hint == "" {
		t.Error("the hint (rdk init --module / go mod init) was lost")
	}
	for _, p := range []string{ManagedDir, "handlers"} {
		if _, err := m.ReadDir(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s exists after a failed apply (err %v)", p, err)
		}
	}
}

func TestRunReportsABrokenDefinitionBeforeAMissingGoMod(t *testing.T) {
	broken := strings.Replace(lambdaYAML, "name: thumbnailer", "name: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 1)
	_, err := Run(lambdaRepo(t, broken, ""), "v")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeBadLambdaName {
		t.Fatalf("err = %v, want bad-lambda-name, not go-mod-missing", err)
	}
}

func TestRunPutsTheGoModModulePathInMainGo(t *testing.T) {
	m := lambdaRepo(t, lambdaYAML, "module github.com/acme/svc\n\ngo 1.24\n")
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	b, err := m.ReadFile(ManagedDir + "/lambda/thumbnailer/main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"github.com/acme/svc/handlers/thumbnailer"`, `"github.com/acme/svc/rdk-managed/lambdaruntime"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("main.go lacks %s:\n%s", want, b)
		}
	}
	if _, err := m.ReadFile("handlers/thumbnailer/handler.go"); err != nil {
		t.Errorf("handler not seeded: %v", err)
	}
}

// A seeded go.mod has the module line and nothing else, so the generated code
// does not build until the runtime's dependencies are required. Apply may not
// edit go.mod, so it says so, with the exact command.
func TestApplyWarnsWhenGoModLacksTheRuntimesDependencies(t *testing.T) {
	res, err := Run(lambdaRepo(t, lambdaYAML, "module example.com/svc\n\ngo 1.24\n"), "v")
	if err != nil {
		t.Fatal(err)
	}
	var got *diag.Diagnostic
	for i, w := range res.Warnings {
		if w.Code == diag.CodeGoModIncomplete {
			got = &res.Warnings[i]
		}
	}
	if got == nil {
		t.Fatalf("no go-mod-incomplete warning in %+v", res.Warnings)
	}
	if !strings.Contains(got.Hint, "go get github.com/aws/aws-lambda-go@v") || !strings.Contains(got.Hint, "go mod tidy") {
		t.Errorf("hint = %q", got.Hint)
	}
	if !strings.Contains(got.Summary, "`go run ./rdk-managed/build`, and so the pipeline, will refuse to build the Lambdas until you run the commands below") {
		t.Errorf("summary = %q", got.Summary)
	}
}

func TestApplyDoesNotWarnWhenGoModHasTheRuntimesDependencies(t *testing.T) {
	gm := "module example.com/svc\n\ngo 1.24\n\nrequire (\n"
	for _, r := range (lambda.Kind{}).GoRequires() {
		gm += "\t" + r.Path + " " + r.Version + "\n"
	}
	gm += ")\n"
	res, err := Run(lambdaRepo(t, lambdaYAML, gm), "v")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		if w.Code == diag.CodeGoModIncomplete {
			t.Errorf("unexpected warning %+v", w)
		}
	}
}
