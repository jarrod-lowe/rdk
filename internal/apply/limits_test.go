package apply

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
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
        - folder: "users/${user}"
`

func limitedRepo(t *testing.T, files map[string]string) *repofs.Mem {
	t.Helper()
	all := map[string]string{"go.mod": goModText, "rdk/photos.yaml": photosYAML, "rdk/files.yaml": limitedYAML}
	for name, body := range files {
		all[name] = body
	}
	return repoOf(t, all)
}

func applyLimits(m repofs.Store) (Result, error) {
	return run(m, Options{Version: "v"}, connect.Resolve, naming.Default{}, defaultOutside())
}

func TestApplyWithLimits(t *testing.T) {
	m := limitedRepo(t, map[string]string{"rdk/dev.yaml": devYAML, "rdk/plain.yaml": strings.ReplaceAll(lambdaYAML, "thumbnailer", "plain")})
	res, err := applyLimits(m)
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
	// Only a role that needs it may ask STS, and there for nothing else.
	for name, want := range map[string]int{"files": 1, "plain": 0} {
		policies := fmt.Sprint(moduleInputs(t, m.ReadFile, name)["policy_statements"])
		if n := strings.Count(policies, "map[actions:[sts:GetScopedCredentials] effect:Allow resources:[*]]"); n != want || strings.Count(policies, "sts:") != want {
			t.Errorf("%s may do %s", name, policies)
		}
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
		"- own-files: The caller's \\*own\\* folder\n  - Allows, on photos: `folder: users/${user}`, `profile: read-write`\n" +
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
	for _, r := range (lambda.Kind{}).LimitGoRequires(false) {
		if strings.Contains(text, r.Path+"@"+r.Version) != want {
			t.Errorf("asks for %s: %v, want %v", r.Path, !want, want)
		}
	}
}

// Only a project with a value from rows is asked for the client of DynamoDB.
func TestApplyWithIDsFromRows(t *testing.T) {
	const dynamodb = "github.com/aws/aws-sdk-go-v2/service/dynamodb@v"
	direct := strings.Replace(limitedYAML, "  photos: [{}]\n", "  photos: [{}]\n  main: [{ rows: [\"A#*\", \"LOGIN#*\"] }]\n", 1)
	rows := strings.Replace(direct, "{ from: token.sub }", "{ from: rows, in: main, partition: \"LOGIN#${token.sub}\", sort: \"ACCT#${user}\" }", 1)
	for name, c := range map[string]struct {
		yaml string
		want bool
	}{"rows": {rows, true}, "no rows": {direct, false}} {
		m := limitedRepo(t, map[string]string{"rdk/dev.yaml": devYAML, "rdk/files.yaml": c.yaml, "rdk/main.yaml": "kind: dynamodb-table\nname: main\ndescription: d\n"})
		res, err := applyLimits(m)
		if err != nil {
			t.Fatal(err)
		}
		checkAsksFor(t, res, true)
		asks := slices.ContainsFunc(res.Warnings, func(d diag.Diagnostic) bool { return strings.Contains(d.Hint, dynamodb) })
		_, missing := m.ReadFile("rdk-managed/lambdalimits/rows.go")
		if asks != c.want || (missing == nil) != c.want {
			t.Errorf("%s: asks for DynamoDB: %v, has rows.go: %v, want %v", name, asks, missing == nil, c.want)
		}
		readme, err := m.ReadFile("rdk-managed/README.md")
		if says := strings.Contains(string(readme), "  - `${user}` is an id from the caller's own rows of main, which are read for each call: what follows `ACCT#` in the sort key, where the partition key is `LOGIN#${token.sub}`\n"); err != nil || says != c.want {
			t.Errorf("%s: the README says %v: %v\n%s", name, says, err, readme)
		}
	}
}

func TestAProjectWithoutLimitsIsNotAskedForTheirModules(t *testing.T) {
	m := limitedRepo(t, map[string]string{"rdk/files.yaml": lambdaYAML})
	res, err := applyLimits(m)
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
	res, err := applyLimits(limitedRepo(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		if w.Code == diag.CodeLimitPolicyUnchecked {
			t.Errorf("%+v", w)
		}
	}
}

// A function whose limits were lost on the way would be built without the launcher, and with
// all of its role.
func TestLimitsThatAreNotResolvedStopTheApply(t *testing.T) {
	_, err := run(limitedRepo(t, nil), Options{Version: "v"}, func(defs []parse.Definition, names connect.Names) (connect.Graph, []diag.Diagnostic) {
		defs = slices.Clone(defs)
		for i := range defs {
			defs[i].Limits = nil
		}
		return connect.Resolve(defs, names)
	}, naming.Default{}, defaultOutside())
	if err == nil || !strings.Contains(err.Error(), "it has 1 limits, and 0 are resolved") {
		t.Errorf("%v", err)
	}
}

// A limit that names no table must not let any of its rows through, whatever else it lets
// through. One that does lets only the caller's through.
func TestLimitsWithATable(t *testing.T) {
	run := func(allow string) (*repofs.Mem, error) {
		text := strings.Replace(limitedYAML, "  photos: [{}]\n", "  photos: [{}]\n  haiku: [{}]\n  main: [{ rows: [\"A#*\"] }]\n", 1) + allow
		m := limitedRepo(t, map[string]string{"rdk/dev.yaml": devYAML, "rdk/files.yaml": text,
			"rdk/main.yaml":  "kind: dynamodb-table\nname: main\ndescription: d\n",
			"rdk/haiku.yaml": "kind: ai-model\nname: haiku\ndescription: d\nmodel: au.anthropic.claude-haiku-4-5-20251001-v1:0\n"})
		_, err := applyLimits(m)
		return m, err
	}
	m, err := run("")
	if err != nil {
		t.Fatal(err)
	}
	limits, err := m.ReadFile("rdk-managed/lambda/files/limits/limits.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(limits), "bedrock:InvokeModel") || strings.Contains(string(limits), "dynamodb") {
		t.Errorf("a limit must let the model through, and nothing of the table:\n%s", limits)
	}
	main, err := m.ReadFile("rdk-managed/terraform/main.tf.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(main), "dynamodb:LeadingKeys") {
		t.Error("the role itself has no access to the table, so this shows nothing")
	}

	if m, err = run("      main: [{ profile: read-only, rows: [\"A#${user}#*\"] }]\n"); err != nil {
		t.Fatal(err)
	}
	if limits, err = m.ReadFile("rdk-managed/lambda/files/limits/limits.go"); err != nil {
		t.Fatal(err)
	}
	if want := `"Resource":"${env:MAIN_TABLE_ARN}","Condition":{"ForAllValues:StringLike":{"dynamodb:LeadingKeys":"A#${user}#*"},"Null":{"dynamodb:LeadingKeys":"false"}}}`; !strings.Contains(string(limits), want) {
		t.Errorf("limits.go lacks %s:\n%s", want, limits)
	}
	readme, err := m.ReadFile("rdk-managed/README.md")
	if want := "  - Allows, on main: `profile: read-only`, `rows: [\"A#${user}#*\"]`\n"; err != nil || !strings.Contains(string(readme), want) {
		t.Errorf("the README lacks %s: %v\n%s", want, err, readme)
	}
}

// A limit holds a caller to an index of their own. One that names no vector bucket lets nothing of
// it through.
func TestLimitsWithAVectorBucket(t *testing.T) {
	run := func(allow string) (string, error) {
		m := limitedRepo(t, map[string]string{"rdk/dev.yaml": devYAML,
			"rdk/files.yaml":  strings.Replace(limitedYAML, "  photos: [{}]\n", "  photos: [{}]\n  search: [{ profile: search }]\n", 1) + allow,
			"rdk/search.yaml": "kind: vector-bucket\nname: search\ndescription: d\n"})
		if _, err := applyLimits(m); err != nil {
			return "", err
		}
		b, err := m.ReadFile("rdk-managed/lambda/files/limits/limits.go")
		return string(b), err
	}
	limits, err := run("")
	if err != nil || strings.Contains(limits, "s3vectors") {
		t.Errorf("a limit must let nothing of the vector bucket through: %v\n%s", err, limits)
	}
	limits, err = run("      search: [{ profile: search, index: \"${user}\" }]\n")
	const want = `"Action":["s3vectors:GetIndex","s3vectors:GetVectors","s3vectors:ListVectors","s3vectors:QueryVectors"],"Resource":"${env:SEARCH_VECTOR_BUCKET_ARN}/index/${user}"}`
	if err != nil || !strings.Contains(limits, want) {
		t.Errorf("limits.go lacks %s: %v\n%s", want, err, limits)
	}
	_, err = run("      search: [{ profile: list-indexes }]\n")
	wantCodes(t, err, diag.CodeLimitTargetCannotNarrow)
}

// Every limit of a function that uses a model lets it, and AWS's limit on a policy counts that.
func TestLimitsWithAModel(t *testing.T) {
	const model = "kind: ai-model\nname: haiku\ndescription: d\nmodel: au.anthropic.claude-haiku-4-5-20251001-v1:0\n"
	const statement = `,{"Effect":"Allow","Action":["bedrock:InvokeModel","bedrock:InvokeModelWithResponseStream"],"Resource":"*"}]}`
	run := func(change func(string) string) (*repofs.Mem, error) {
		m := limitedRepo(t, map[string]string{"rdk/haiku.yaml": model, "rdk/dev.yaml": devYAML, "rdk/files.yaml": change(limitedYAML)})
		_, err := applyLimits(m)
		return m, err
	}
	connected := func(text string) string {
		return strings.Replace(text, "  photos: [{}]\n", "  photos: [{}]\n  haiku: [{}]\n", 1)
	}
	m, err := run(connected)
	if err != nil {
		t.Fatal(err)
	}
	limits, _ := m.ReadFile("rdk-managed/lambda/files/limits/limits.go")
	readme, _ := m.ReadFile("rdk-managed/README.md")
	if strings.Count(string(limits), statement) != 1 || !strings.Contains(string(readme), "  - Allows, as every limit here does, the use of: haiku\n") {
		t.Errorf("%s", limits)
	}
	if m, err = run(func(text string) string { return text }); err != nil {
		t.Fatal(err)
	}
	if limits, _ = m.ReadFile("rdk-managed/lambda/files/limits/limits.go"); strings.Contains(string(limits), "bedrock") {
		t.Error("a function that uses no model has it in its limits")
	}
	_, err = run(func(text string) string { return connected(text) + "      haiku: [{}]\n" })
	wantCodes(t, err, diag.CodeLimitTargetCannotNarrow)
	if !strings.Contains(err.Error(), "not needed") {
		t.Error(err)
	}

	// Two folders that only just fit without the model do not with it.
	long := func(n int, text string) string {
		return strings.Replace(text, "        - folder: \"users/${user}\"\n", "        - folder: \"users/${user}\"\n        - folder: \""+strings.Repeat("a", n)+"/${user}\"\n", 1)
	}
	longest := func(change func(string) string) int {
		return sort.Search(198, func(n int) bool {
			_, err := run(func(s string) string { return change(long(n+1, s)) })
			return err != nil
		})
	}
	// The folder is in the policy twice.
	added := len(statement) - len("]}")
	without, with := longest(func(s string) string { return s }), longest(connected)
	if without == 198 || with == 0 || without-with < added/2 || without-with > added/2+1 {
		t.Errorf("a folder of %d characters fits without the model, and of %d with it, which adds %d", without, with, added)
	}
	_, err = run(func(s string) string { return connected(long(with+1, s)) })
	wantCodes(t, err, diag.CodeLimitPolicyTooLarge)
}
