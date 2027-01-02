package lambda

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda/lambdalimits"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const httpRequestName, httpResponseName = "APIGatewayV2HTTPRequest", "APIGatewayV2HTTPResponse"

// ownFiles is a limit as the resolver gives it, for a value of the given source.
func ownFiles(source offer.LimitSource, detail string) offer.Limit {
	return offer.Limit{
		Name: "own-files", Description: "The caller's own\nfolder",
		Values:    []offer.LimitValue{{Name: "user", Source: source, Detail: detail}},
		Allow:     []offer.LimitEntry{{Target: "uploads", Settings: map[string]any{"folder": "users/${user}/"}}},
		Policy:    `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"${env:UPLOADS_BUCKET_ARN}/users/${user}/*"}]}`,
		Variables: map[string]offer.Length{"UPLOADS_BUCKET_ARN": offer.Between(20, 83)},
	}
}

// byRow is a limit for one of the caller's accounts, as the resolver gives it.
func byRow(name, value, partition string) offer.Limit {
	return offer.Limit{
		Name: name, Description: "d",
		Values: []offer.LimitValue{{Name: value, Source: offer.FromRows, Rows: &offer.LimitRows{In: "main", Partition: partition, Sort: "ACCT#", Variable: "MAIN_TABLE_NAME",
			Table:  offer.RowTable{PartitionKey: "PK", SortKey: "S\"K", Expiry: "ttl"},
			Values: []offer.LimitValue{{Name: "token.sub", Source: offer.FromToken, Detail: "sub"}}}}},
		Policy: `{"Statement":[{"Resource":"x/${` + value + `}/*"}]}`,
	}
}

const login = "LOGIN#${token.sub}"

// requires is what a project with a function asks for, and with limits, and rows in them.
func requires(limits, rows bool) []emit.GoRequire {
	out := Kind{}.GoRequires()
	if limits {
		out = append(out, Kind{}.LimitGoRequires(rows)...)
	}
	return out
}

func genLimited(t *testing.T, in, out schema.TypeRef, limits ...offer.Limit) *recorder {
	t.Helper()
	anyRows := false
	for _, l := range limits {
		anyRows = anyRows || offer.HasRows(l.Values)
	}
	r := newRecorder()
	attrs := map[string]any{"name": "files", "description": "d", "input": in, "output": out}
	if err := New().Generate(attrs, emit.Context{ModulePath: "example.com/m", Limits: limits, GoRequires: requires(true, anyRows)}, r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTheFilesOfAFunctionWithLimits(t *testing.T) {
	second := ownFiles(offer.FromToken, "a \"claim\"")
	second.Name = "all-of-1"
	r := genLimited(t, aws(httpRequestName), aws(httpResponseName), ownFiles(offer.FromToken, "sub"), second)
	if got, want := strings.Join(keys(r.managed), " "), "lambda/files/limits/limits.go lambda/files/main.go lambda/files/main_test.go"; got != want {
		t.Errorf("managed = %s, want %s", got, want)
	}
	if got := strings.Join(keys(r.seeds), " "); got != "handlers/files/handler.go" {
		t.Errorf("seeds = %s", got)
	}
	for _, want := range []string{"OwnFiles(ctx context.Context) (aws.Config, error)", "AllOf1(ctx context.Context) (aws.Config, error)",
		"// OwnFiles is the limit own-files: The caller's own folder\n", "`" + second.Policy + "`", `lambdalimits.JWTClaim("user", "a \"claim\"")`} {
		if !strings.Contains(r.managed["lambda/files/limits/limits.go"], want) {
			t.Errorf("limits.go lacks %q:\n%s", want, r.managed["lambda/files/limits/limits.go"])
		}
	}
	if !strings.Contains(r.managed["lambda/files/main.go"], "http.StatusForbidden") {
		t.Error("an HTTP caller gets no 403")
	}
	if r := genLimited(t, user("Request"), user("Result"), ownFiles(offer.FromInput, "id")); strings.Contains(r.managed["lambda/files/main.go"], "http") {
		t.Errorf("a function that is no API answers as one:\n%s", r.managed["lambda/files/main.go"])
	}
	if h := r.seeds["handlers/files/handler.go"]; !strings.Contains(h, "caller.OwnFiles(ctx)") {
		t.Errorf("the handler does not show how to use a limit:\n%s", h)
	}
}

// As for lambdaruntime: what ships is what is tested here, without its tests.
func TestTheRuntimeForLimitsIsRdksOwnByteForByte(t *testing.T) {
	r := genLimited(t, user("In"), user("Out"), ownFiles(offer.FromInput, "id"))
	if _, there := r.shared["lambdalimits/rows.go"]; there {
		t.Error("a function without values from rows gets the client of DynamoDB")
	}
	r = genLimited(t, aws(httpRequestName), aws(httpResponseName), byRow("one-account", "account", login))
	want := map[string]bool{"launcher/main.go": true}
	for _, pattern := range []string{"lambdalimits/*.go", "lambdalimits/launch/*.go", "lambdalimits/launch/variables.txt"} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %v %v", pattern, files, err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			if f == "lambdalimits/queues.go" { // only for a function that handles queues
				if _, there := r.shared[f]; there {
					t.Error("a function without queues gets the client of SQS")
				}
				continue
			}
			if f == "lambdalimits/secrets.go" { // only for one that connects to a secret
				if _, there := r.shared[f]; there {
					t.Error("a function without secrets gets the client of Secrets Manager")
				}
				continue
			}
			if f == "lambdalimits/sending.go" { // only for one that sends messages of a schema to a queue
				if _, there := r.shared[f]; there {
					t.Error("a function that sends to no queue gets the client of SQS")
				}
				continue
			}
			want[f] = true
			if b, _ := os.ReadFile(f); r.shared[f] != string(b) {
				t.Errorf("%s differs from rdk's own", f)
			}
		}
	}
	for f := range r.shared {
		if !want[f] && !strings.HasPrefix(f, "lambdaruntime/") && !strings.HasPrefix(f, "build/") {
			t.Errorf("%s is emitted, too", f)
		}
	}
	// The tests' launcher is what the tests in lambdalimits start.
	tests, err := os.ReadFile("lambdalimits/testdata/launcher/main.go")
	if err != nil || !strings.Contains(r.shared["launcher/main.go"], `func main() { launch.Start("function") }`) || !strings.Contains(string(tests), `func main() { launch.Start("function") }`) {
		t.Errorf("the launcher is %s, %v", r.shared["launcher/main.go"], err)
	}
}

// Limits that use the same rows read them once, and have one list. One function with rows
// changes nothing for the others but the list of modules.
func TestTheFilesOfAFunctionWithIDsFromRows(t *testing.T) {
	r := genLimited(t, aws(httpRequestName), aws(httpResponseName), byRow("one-account", "account", login), ownFiles(offer.FromToken, "sub"),
		byRow("read-account", "account", login), byRow("renamed", "acct_id", login), byRow("team", "team", "TEAM#${token.sub}"))
	limits := r.managed["lambda/files/limits/limits.go"]
	for want, n := range map[string]int{
		"OneAccount(ctx context.Context, id string) (aws.Config, error)":        2, // in the interface, and as a method
		"OwnFiles(ctx context.Context) (aws.Config, error)":                     2,
		"\tAccounts() []string\n":                                               1,
		"func (c caller) AcctIds() []string { return c.rowsAccounts.List() }\n": 1,
		"\tAcctIds() []string\n":                                                1,
		"\tTeams() []string\n":                                                  1,
		"= lambdalimits.Rows{":                                                  2,
		"Read(ctx, in, c.rowsAccounts)":                                         3,
		"Read(ctx, in, c.rowsTeams)":                                            1,
		"NewByRow(limitTeam, r.rowsTeams)":                                      1,
		"New[In](limitOwnFiles)":                                                1,
		`lambdalimits.JWTClaim("token.sub", "sub")`:                             2,
		`"S\"K"`: 2,
		"var ErrRefused = lambdalimits.ErrRefused": 1,
	} {
		if got := strings.Count(limits, want); got != n {
			t.Errorf("limits.go has %q %d times, want %d:\n%s", want, got, n, limits)
		}
	}
	if h := r.seeds["handlers/files/handler.go"]; !strings.Contains(h, "caller.OneAccount(ctx, id)") || !strings.Contains(h, "caller.Accounts()") {
		t.Errorf("the handler does not show how to use an id:\n%s", h)
	}
	if v := r.shared["build/versions.go"]; !strings.Contains(v, "service/dynamodb") {
		t.Errorf("the build program does not ask for DynamoDB:\n%s", v)
	}
	if v := genLimited(t, aws(httpRequestName), aws(httpResponseName), ownFiles(offer.FromToken, "sub")); strings.Contains(v.shared["build/versions.go"], "dynamodb") || strings.Contains(v.managed["lambda/files/limits/limits.go"], "ErrRefused") {
		t.Error("a project without rows has something of them")
	}
}

// A project without limits is not asked for what they need, and a function without them is
// generated as if no other had them, but for the list that the build program shares.
func TestLimitsChangeNothingForOtherFunctions(t *testing.T) {
	plain := gen(t, "thumbnailer", user("A"), user("B"))
	other := newRecorder()
	attrs := map[string]any{"name": "thumbnailer", "description": "d", "input": user("A"), "output": user("B")}
	if err := New().Generate(attrs, emit.Context{ModulePath: "example.com/m", GoRequires: requires(true, false)}, other); err != nil {
		t.Fatal(err)
	}
	const versions = "build/versions.go"
	for _, r := range New().LimitGoRequires(false) {
		if strings.Contains(plain.shared[versions], strconv.Quote(r.Path)) {
			t.Errorf("a project without limits is asked for %s", r.Path)
		}
		if !strings.Contains(other.shared[versions], strconv.Quote(r.Path)) {
			t.Errorf("a project with limits is not asked for %s", r.Path)
		}
	}
	delete(plain.shared, versions)
	delete(other.shared, versions)
	if !reflect.DeepEqual(plain, other) {
		t.Error("the function differs")
	}
}

func TestCheckLimits(t *testing.T) {
	token, role, field := ownFiles(offer.FromToken, "sub"), ownFiles(offer.FromCaller, "role"), ownFiles(offer.FromInput, "id")
	named := func(l offer.Limit, name string) offer.Limit { l.Name = name; return l }
	policy := func(resource string, arn offer.Length) offer.Limit {
		l := token
		l.Policy = `{"Statement":[{"Resource":"` + resource + `"}]}`
		l.Variables = map[string]offer.Length{"UPLOADS_BUCKET_ARN": arn}
		return l
	}
	unresolved := token
	unresolved.Policy = ""
	http, own := aws(httpRequestName), user("Request")
	account := byRow("one-account", "account", login)
	source := func(l offer.Limit, v offer.LimitValue) offer.Limit {
		rows := *l.Values[0].Rows
		rows.Values, rows.Partition = []offer.LimitValue{v}, "LOGIN#${"+v.Name+"}"
		l.Values = []offer.LimitValue{{Name: l.Values[0].Name, Source: offer.FromRows, Rows: &rows}}
		return l
	}
	sorted := func(l offer.Limit, sort string) offer.Limit {
		l = source(l, l.Values[0].Rows.Values[0])
		l.Values[0].Rows.Sort = sort
		return l
	}
	byRole := source(account, offer.LimitValue{Name: "caller.role", Source: offer.FromCaller, Detail: "role"})
	byField := source(account, offer.LimitValue{Name: "input.id", Source: offer.FromInput, Detail: "id"})
	path := ownFiles(offer.FromPath, "acct")
	forAll := offer.Limit{Name: "for-all", Description: "d", Policy: `{"Statement":[{"Resource":"x/*"}]}`}
	const partition, value = "limits.one-account.values.account.partition", "limits.one-account.values.account"
	const from, allow = "limits.own-files.values.user.from", "limits.own-files.allow"
	// What is not the variable and the caller's 256, for {"Statement":[{"Resource":"ARN/USER"}]}
	const rest = len(`{"Statement":[{"Resource":"/"}]}`)

	for name, c := range map[string]struct {
		input  any
		limits []offer.Limit
		want   []string // code and field
		says   string
	}{
		"a token":                         {http, []offer.Limit{token}, nil, ""},
		"a role":                          {http, []offer.Limit{role, named(role, "other")}, nil, ""},
		"a field":                         {own, []offer.Limit{field}, nil, ""},
		"a limit with another error":      {http, []offer.Limit{unresolved}, nil, ""},
		"a token without an API":          {own, []offer.Limit{token}, []string{diag.CodeLimitInputMismatch, from}, httpRequestName},
		"a token of another AWS event":    {aws("S3Event"), []offer.Limit{token}, []string{diag.CodeLimitInputMismatch, from}, httpRequestName},
		"a role without an API":           {own, []offer.Limit{role}, []string{diag.CodeLimitInputMismatch, from}, httpRequestName},
		"a field of an AWS event":         {aws("S3Event"), []offer.Limit{field}, []string{diag.CodeLimitInputMismatch, from}, "S3Event"},
		"a field of a request":            {http, []offer.Limit{field}, []string{diag.CodeLimitInputMismatch, from}, "token"},
		"a path that nothing calls":       {http, []offer.Limit{path}, []string{diag.CodeLimitInputMismatch, from}, "http-api"},
		"a path in a type of its own":     {own, []offer.Limit{path}, []string{diag.CodeLimitInputMismatch, from}, "http-api"},
		"no values":                       {own, []offer.Limit{forAll}, nil, ""},
		"no values beside a token":        {http, []offer.Limit{forAll, token}, nil, ""},
		"two kinds of caller":             {http, []offer.Limit{token, named(role, "other")}, []string{diag.CodeLimitCallersMixed, "limits.other.values.user.from"}, "two functions"},
		"one Go name":                     {http, []offer.Limit{named(token, "a-1"), named(token, "a1")}, []string{diag.CodeLimitNameClash, "limits.a1"}, "A1"},
		"a value in a word":               {http, []offer.Limit{policy("${env:UPLOADS_BUCKET_ARN}/x${user}/*", offer.AtMost(9))}, []string{diag.CodeLimitValueUnsafe, allow}, "letter or digit"},
		"a wildcard after a value":        {http, []offer.Limit{policy("${env:UPLOADS_BUCKET_ARN}/${user}*", offer.AtMost(9))}, []string{diag.CodeLimitValueUnsafe, allow}, "wildcard"},
		"as long as it may be":            {http, []offer.Limit{policy("${env:UPLOADS_BUCKET_ARN}/${user}", offer.AtMost(2048-256-rest))}, nil, ""},
		"one too long":                    {http, []offer.Limit{policy("${env:UPLOADS_BUCKET_ARN}/${user}", offer.AtMost(2048-256-rest+1))}, []string{diag.CodeLimitPolicyTooLarge, allow}, "2049"},
		"an unknown length":               {http, []offer.Limit{policy("${env:UPLOADS_BUCKET_ARN}/${user}", offer.AtLeast(9))}, []string{diag.CodeLimitPolicyUnchecked, allow}, "UPLOADS_BUCKET_ARN"},
		"rows":                            {http, []offer.Limit{account, token}, nil, ""},
		"the same rows twice":             {http, []offer.Limit{account, named(account, "other")}, nil, ""},
		"rows by a field":                 {own, []offer.Limit{byField}, nil, ""},
		"rows by a token, without an API": {own, []offer.Limit{account}, []string{diag.CodeLimitInputMismatch, partition}, httpRequestName},
		"rows by a field of a request":    {http, []offer.Limit{byField}, []string{diag.CodeLimitInputMismatch, partition}, "token"},
		"rows by another kind of caller":  {http, []offer.Limit{token, byRole}, []string{diag.CodeLimitCallersMixed, partition}, "two functions"},
		"rows by a value in a word":       {http, []offer.Limit{byRow("one-account", "account", "LOGIN${token.sub}")}, []string{diag.CodeLimitValueUnsafe, value}, "letter or digit"},
		"an id in a word":                 {http, []offer.Limit{sorted(account, "ACCT")}, []string{diag.CodeLimitValueUnsafe, value}, "separates"},
		"one name for two sorts of rows":  {http, []offer.Limit{account, byRow("other", "account", "TEAM#${token.sub}")}, []string{diag.CodeLimitNameClash, "limits.other.values.account"}, "Accounts"},
		"one name for two starts":         {http, []offer.Limit{account, named(sorted(account, "TEAM#"), "other")}, []string{diag.CodeLimitNameClash, "limits.other.values.account"}, "Accounts"},
		"one name for two values":         {http, []offer.Limit{account, byRow("other", "Account", login)}, []string{diag.CodeLimitNameClash, "limits.other.values.Account"}, "Accounts"},
		"a limit with the name of a list": {http, []offer.Limit{account, named(token, "accounts")}, []string{diag.CodeLimitNameClash, value}, `"accounts"`},
		"too long in any case":            {http, []offer.Limit{policy("${env:UPLOADS_BUCKET_ARN}/${user}", offer.AtLeast(2000))}, []string{diag.CodeLimitPolicyTooLarge, allow}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			text := ""
			for _, fe := range New().CheckLimits(map[string]any{"name": "files", "input": c.input}, c.limits) {
				got = append(got, fe.Code, fe.Field)
				text += fe.Summary + fe.Hint
			}
			if fmt.Sprint(got) != fmt.Sprint(c.want) || !strings.Contains(text, c.says) {
				t.Errorf("got %v: %s\nwant %v with %q", got, text, c.want, c.says)
			}
		})
	}
	if lambdalimits.MaxPolicy != 2048 {
		t.Error("the numbers above are for another limit")
	}
}

// An http-api whose calls roles sign can give a path. rdk apply checks which.
func TestALimitByThePath(t *testing.T) {
	path, role, token := ownFiles(offer.FromPath, "acct"), ownFiles(offer.FromCaller, "role"), ownFiles(offer.FromToken, "sub")
	role.Name, token.Name = "z-role", "z-token"
	attrs := map[string]any{"name": "files", "input": aws(httpRequestName), schema.CalledBy: []schema.Caller{{Name: "core", Kind: "http-api"}}}
	if got := New().CheckLimits(attrs, []offer.Limit{path, role}); len(got) > 0 {
		t.Errorf("%+v", got)
	}
	got := New().CheckLimits(attrs, []offer.Limit{path, token})
	if len(got) != 1 || got[0].Code != diag.CodeLimitCallersMixed || got[0].Field != "limits.z-token.values.user.from" {
		t.Errorf("%+v", got)
	}

	forAll := offer.Limit{Name: "for-all", Description: "d", Policy: `{"Statement":[{"Resource":"x/*"}]}`}
	code := genLimited(t, aws(httpRequestName), aws(httpResponseName), path, forAll).managed["lambda/files/limits/limits.go"]
	for _, want := range []string{`lambdalimits.PathVariable("user", "acct")`, "It is for the {acct} in the call's path", "It is the same for every caller."} {
		if strings.Count(code, want) != 1 {
			t.Errorf("limits.go has %q %d times:\n%s", want, strings.Count(code, want), code)
		}
	}
}

// The launcher takes these out of the environment, and the function would only find that
// they are not there.
func TestAVariableThatTheLauncherTakesOut(t *testing.T) {
	attrs := map[string]any{"name": "files", "input": aws(httpRequestName), "variables": map[string]any{
		"PAGE_SIZE": 1, "AWS_PROFILE": "x", "AWS_EC2_METADATA_DISABLED": "false"}}
	var got []string
	for _, fe := range New().CheckLimits(attrs, []offer.Limit{ownFiles(offer.FromToken, "sub")}) {
		got = append(got, fe.Code+" "+fe.Field)
	}
	const code = diag.CodeLimitVariableRemoved + " variables."
	if want := []string{code + "AWS_EC2_METADATA_DISABLED", code + "AWS_PROFILE"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := New().CheckLimits(attrs, nil); len(got) != 0 {
		t.Errorf("without limits: %v", got)
	}
}
