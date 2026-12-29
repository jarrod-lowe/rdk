package apply

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/testkit/folders"
)

const limitedYAML = `kind: lambda
name: files
description: Serves each person their own files
input: { aws: APIGatewayV2HTTPRequest }
output: { aws: APIGatewayV2HTTPResponse }
connections:
  photos: [{}]
limits:
  own-files:
    description: The caller's *own* folder
    values:
      user: { from: token.sub }
    allow:
      photos:
        - folder: "users/${user}/"
`

func limitedRepo(t *testing.T, files map[string]string) *repofs.Mem {
	t.Helper()
	all := map[string]string{"go.mod": goModText, "rdk/photos.yaml": photosYAML, "rdk/files.yaml": limitedYAML}
	for name, body := range files {
		all[name] = body
	}
	return repoOf(t, all)
}

func applyFolders(m repofs.Store) (Result, error) {
	return run(m, Options{Version: "v"}, folders.Resolve, naming.Default{}, defaultOutside())
}

func TestApplyWithLimits(t *testing.T) {
	m := limitedRepo(t, map[string]string{"rdk/dev.yaml": devYAML, "rdk/plain.yaml": strings.ReplaceAll(lambdaYAML, "thumbnailer", "plain")})
	res, err := applyFolders(m)
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := m.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	limits := read("rdk-managed/lambda/files/limits/limits.go")
	for _, want := range []string{
		`{"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:DeleteObject","s3:AbortMultipartUpload"],"Resource":"${env:PHOTOS_BUCKET_ARN}/users/${user}/*"}`,
		`{"Effect":"Allow","Action":"s3:ListBucket","Resource":"${env:PHOTOS_BUCKET_ARN}","Condition":{"StringLike":{"s3:prefix":"users/${user}/*"}}}`,
		`lambdalimits.JWTClaim("user", "sub")`,
	} {
		if !strings.Contains(limits, want) {
			t.Errorf("limits.go lacks %s:\n%s", want, limits)
		}
	}
	// The variable is one that the function gets.
	if root := read("rdk-managed/terraform/main.tf.json"); !strings.Contains(root, `"PHOTOS_BUCKET_ARN"`) {
		t.Errorf("the function does not get the variable of the policy:\n%s", root)
	}
	if strings.Contains(read("rdk-managed/lambda/plain/main.go"), "limits") {
		t.Error("a function without limits has some")
	}
	if _, err := m.ReadFile("rdk-managed/lambda/plain/limits/limits.go"); err == nil {
		t.Error("a function without limits has a package of them")
	}
	// The build program checks go.mod for the same modules as the warning below.
	if versions := read("rdk-managed/build/versions.go"); !strings.Contains(versions, "aws-sdk-go-v2/service/sts") {
		t.Errorf("the build program does not ask for STS:\n%s", versions)
	}
	readme := read("rdk-managed/README.md")
	for _, want := range []string{
		"- own-files: The caller's \\*own\\* folder\n  - Allows, on photos: `folder: users/${user}/`, `profile: read-write`\n" +
			"  - `${user}` is the claim `sub` of the login token, which the API has checked\n",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README lacks %q:\n%s", want, readme[strings.Index(readme, "## Connections"):])
		}
	}
	if n := strings.Count(readme, "Limits."); n != 1 {
		t.Errorf("the README has %d lists of limits", n)
	}
	checkAsksFor(t, res, true)
	for _, w := range res.Warnings {
		if w.Code == diag.CodeLimitPolicyUnchecked {
			t.Errorf("the names are known, and there is %+v", w)
		}
	}
}

// checkAsksFor checks whether the go.mod warning names what limits need.
func checkAsksFor(t *testing.T, res Result, want bool) {
	t.Helper()
	text := ""
	for _, w := range res.Warnings {
		if w.Code == diag.CodeGoModIncomplete {
			text += w.Hint
		}
	}
	if !strings.Contains(text, "aws-lambda-go@") {
		t.Fatalf("no warning for go.mod: %+v", res.Warnings)
	}
	for _, r := range (lambda.Kind{}).LimitGoRequires() {
		if strings.Contains(text, r.Path+"@"+r.Version) != want {
			t.Errorf("asks for %s: %v, want %v", r.Path, !want, want)
		}
	}
}

func TestAProjectWithoutLimitsIsNotAskedForTheirModules(t *testing.T) {
	m := limitedRepo(t, map[string]string{"rdk/files.yaml": lambdaYAML})
	res, err := applyFolders(m)
	if err != nil {
		t.Fatal(err)
	}
	checkAsksFor(t, res, false)
	for _, name := range []string{"lambdalimits/limits.go", "launcher/main.go"} {
		if _, err := m.ReadFile("rdk-managed/" + name); err == nil {
			t.Errorf("rdk-managed gains %s", name)
		}
	}
}

// Without an environment no name has a length, and no-environments says so.
func TestNoEnvironmentSaysNothingOfTheLengthOfAPolicy(t *testing.T) {
	res, err := applyFolders(limitedRepo(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		if w.Code == diag.CodeLimitPolicyUnchecked {
			t.Errorf("%+v", w)
		}
	}
}

// No real kind can be narrowed yet. This changes with the first that can.
func TestARealBucketCannotBeInALimitYet(t *testing.T) {
	_, err := run(limitedRepo(t, nil), Options{Version: "v"}, connect.Resolve, naming.Default{}, defaultOutside())
	errs := diagnosticsOf(err)
	if len(errs) != 1 || errs[0].Code != diag.CodeLimitTargetCannotNarrow || errs[0].File != "files.yaml" || !strings.Contains(errs[0].Summary, "s3-bucket") {
		t.Errorf("%v", err)
	}
}

func diagnosticsOf(err error) []diag.Diagnostic {
	var out []diag.Diagnostic
	_, _ = diag.MapDiagnostics(err, func(d diag.Error) diag.Error { out = append(out, d.Diagnostic); return d })
	return out
}

// A function whose limits were lost on the way would be built without the launcher, and with
// all of its role.
func TestLimitsThatAreNotResolvedStopTheApply(t *testing.T) {
	_, err := run(limitedRepo(t, nil), Options{Version: "v"}, func(defs []parse.Definition, names connect.Names) (connect.Graph, []diag.Diagnostic) {
		defs = slices.Clone(defs)
		for i := range defs {
			defs[i].Limits = nil
		}
		return folders.Resolve(defs, names)
	}, naming.Default{}, defaultOutside())
	if err == nil || !strings.Contains(err.Error(), "it has 1 limits, and 0 are resolved") {
		t.Errorf("%v", err)
	}
}
