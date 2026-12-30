package lambdalimits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// fakeTable answers Query as DynamoDB does, by the expressions that it is sent: a filter that
// is not there filters nothing. A page is what was read, before the filter.
type fakeTable struct {
	*httptest.Server
	mu       sync.Mutex
	rows     []map[string]string // S, but for gone, which is N
	pageSize int
	requests []queryRequest
	auth     []string
	// answer, if set, is what it does in place of the usual answer.
	answer func(w http.ResponseWriter, r *http.Request)
}

type queryRequest struct {
	TableName, KeyConditionExpression, FilterExpression, ProjectionExpression string
	ConsistentRead                                                            bool
	ExpressionAttributeNames                                                  map[string]string
	ExpressionAttributeValues                                                 map[string]map[string]string
	ExclusiveStartKey                                                         map[string]map[string]string
}

func newFakeTable(t *testing.T, rows ...map[string]string) *fakeTable {
	t.Helper()
	f := &fakeTable{rows: rows, pageSize: 1000}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if target := r.Header.Get("X-Amz-Target"); target != "DynamoDB_20120810.Query" {
			t.Errorf("DynamoDB was asked for %s", target)
		}
		b, _ := io.ReadAll(r.Body)
		var q queryRequest
		if err := json.Unmarshal(b, &q); err != nil {
			t.Error(err)
		}
		f.requests, f.auth = append(f.requests, q), append(f.auth, r.Header.Get("Authorization")+" "+r.Header.Get("X-Amz-Security-Token"))
		w.Header().Set("X-Amzn-Requestid", "req-7")
		if f.answer != nil {
			f.answer(w, r)
			return
		}
		f.query(t, w, q)
	}))
	t.Cleanup(f.Close)
	return f
}

var (
	keyCondition = regexp.MustCompile(`^(#\w+) = (:\w+) AND begins_with\((#\w+), (:\w+)\)$`)
	absent       = regexp.MustCompile(`^attribute_not_exists\((#\w+)\)$`)
	later        = regexp.MustCompile(`^(#\w+) > (:\w+)$`)
)

func (f *fakeTable) query(t *testing.T, w http.ResponseWriter, q queryRequest) {
	name, value := q.ExpressionAttributeNames, q.ExpressionAttributeValues
	c := keyCondition.FindStringSubmatch(q.KeyConditionExpression)
	if c == nil {
		t.Errorf("the key condition is %s", q.KeyConditionExpression)
		return
	}
	keep := func(row map[string]string) bool {
		if q.FilterExpression == "" {
			return true
		}
		for _, part := range strings.Split(q.FilterExpression, " OR ") {
			if m := absent.FindStringSubmatch(part); m != nil {
				if _, there := row[name[m[1]]]; !there {
					return true
				}
			} else if m := later.FindStringSubmatch(part); m != nil {
				has, err := strconv.ParseInt(row[name[m[1]]], 10, 64)
				limit, _ := strconv.ParseInt(value[m[2]]["N"], 10, 64)
				if err == nil && has > limit {
					return true
				}
			} else {
				t.Errorf("the filter has %s", part)
			}
		}
		return false
	}
	after := ""
	if q.ExclusiveStartKey != nil {
		after = q.ExclusiveStartKey[name[c[3]]]["S"]
	}
	items, read, last := []map[string]map[string]string{}, 0, ""
	more := false
	for _, row := range f.rows {
		sort := row[name[c[3]]]
		if row[name[c[1]]] != value[c[2]]["S"] || !strings.HasPrefix(sort, value[c[4]]["S"]) || sort <= after {
			continue
		}
		if read == f.pageSize {
			more = true
			break
		}
		read, last = read+1, sort
		if keep(row) {
			items = append(items, map[string]map[string]string{name[q.ProjectionExpression]: {"S": sort}})
		}
	}
	out := map[string]any{"Items": items, "Count": len(items)}
	if more {
		out["LastEvaluatedKey"] = map[string]any{name[c[1]]: value[c[2]], name[c[3]]: map[string]string{"S": last}}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeTable) endpoint(o *dynamodb.Options) {
	o.BaseEndpoint = aws.String(f.URL)
	o.RetryMaxAttempts = 1
}

func row(partition, sort string) map[string]string {
	return map[string]string{"Part": partition, "Sort": sort}
}

func until(expires time.Time, row map[string]string) map[string]string {
	row["gone"] = strconv.FormatInt(expires.Unix(), 10)
	return row
}

func accountRows() Rows {
	return Rows{Table: "CORE_TABLE_NAME", PartitionKey: "Part", SortKey: "Sort", Expiry: "gone",
		Partition: "LOGIN#${token.iss}#${token.sub}", Sort: "ACCT#", Values: []Value{JWTClaim("token.iss", "iss"), JWTClaim("token.sub", "sub")}}
}

const accountPolicy = `{"Statement":[{"Effect":"Allow","Action":"dynamodb:Query","Resource":"arn","Condition":{"ForAllValues:StringLike":{"dynamodb:LeadingKeys":"A#${account}#*"}}}]}`

func oneAccount() Limit {
	return Limit{Name: "one-account", Policy: accountPolicy, Values: []Value{RowID("account")}}
}

type apiRequest = events.APIGatewayV2HTTPRequest

// accounts is the reader and the limiter of a function, as the generated code makes them.
type accounts struct {
	reader  *RowReader[apiRequest]
	limiter *RowLimiter[apiRequest]
}

func newAccounts(t *testing.T, table *fakeTable, sts *fakeSTS, limit Limit) accounts {
	t.Helper()
	t.Setenv("AWS_REGION", "ap-southeast-2")
	t.Setenv("CORE_TABLE_NAME", "demo-dev-core")
	reader, err := newRowReader[apiRequest](accountRows(), &baseCredentials, table.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	limiter, err := newByRow(limit, reader, &baseCredentials, sts.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	return accounts{reader, limiter}
}

func (a accounts) read(ctx context.Context, in apiRequest) (*IDs, *RowCaller, error) {
	ids, err := a.reader.Read(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	caller, err := a.limiter.Read(ctx, in, ids)
	return ids, caller, err
}

func login(iss, sub string) apiRequest { return jwtRequest(map[string]string{"iss": iss, "sub": sub}) }

func TestACallerGetsOnlyTheirOwnIDs(t *testing.T) {
	f := newFakeSTS(t)
	table := newFakeTable(t, row("LOGIN#i#ann", "ACCT#1"), row("LOGIN#i#ann", "ACCT#2"), row("LOGIN#i#ann", "NAME"), row("LOGIN#i#bob", "ACCT#3"))
	a := newAccounts(t, table, f, oneAccount())
	ctx := context.Background()

	ids, caller, err := a.read(ctx, login("i", "ann"))
	if err != nil {
		t.Fatal(err)
	}
	if got := ids.List(); !slices.Equal(got, []string{"1", "2"}) {
		t.Fatalf("ids = %q", got)
	}
	ids.List()[0] = "3" // a copy
	if got := ids.List(); got[0] != "1" {
		t.Errorf("the function changed the list: %q", got)
	}
	if f.calls() != 0 {
		t.Error("STS was asked before the function asked")
	}
	cfg, err := caller.Config(ctx, "2")
	if err != nil {
		t.Fatal(err)
	}
	if keyOf(t, cfg) != "ASIALIMITED1" || !strings.Contains(f.policies[0], `"dynamodb:LeadingKeys":"A#2#*"`) {
		t.Errorf("%s with %s", keyOf(t, cfg), f.policies[0])
	}
	for _, id := range []string{"3", "", "1#", "*", "x", "ACCT#1", "1 "} {
		if _, err := caller.Config(ctx, id); !errors.Is(err, ErrRefused) {
			t.Errorf("the id %q gives %v", id, err)
		} else if id == "3" {
			checkText(t, err, `"3"`, `"one-account"`)
		}
	}
	if f.calls() != 1 {
		t.Errorf("STS had %d calls", f.calls())
	}

	// What is asked of DynamoDB, and by whom.
	q := table.requests[0]
	if q.TableName != "demo-dev-core" || !q.ConsistentRead || q.ProjectionExpression != "#sort" || len(table.requests) != 1 || q.ExpressionAttributeNames["#sort"] != "Sort" {
		t.Errorf("%d queries: %+v", len(table.requests), q)
	}
	if !strings.Contains(table.auth[0], "Credential=ASIABASE/") || !strings.HasSuffix(table.auth[0], " "+baseToken) {
		t.Errorf("the rows were not read with the function's own credentials: %s", table.auth[0])
	}
}

// The handler has the same input, whose claims it can change. The caller is who they were before.
func TestTheHandlerCannotChangeTheCaller(t *testing.T) {
	f := newFakeSTS(t)
	table := newFakeTable(t, row("LOGIN#i#ann", "ACCT#1"), row("LOGIN#i#bob", "ACCT#2"))
	limit := oneAccount()
	limit.Policy = strings.Replace(accountPolicy, "A#${account}#*", "A#${account}#NOTES#${user}", 1)
	limit.Values = append(limit.Values, JWTClaim("user", "sub"))
	a := newAccounts(t, table, f, limit)
	in := login("i", "ann")
	_, caller, err := a.read(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	in.RequestContext.Authorizer.JWT.Claims["sub"] = "bob"
	if _, err := caller.Config(context.Background(), "1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.policies[0], `"A#1#NOTES#ann"`) {
		t.Errorf("the policy is for another caller: %s", f.policies[0])
	}
	if _, err := caller.Config(context.Background(), "2"); !errors.Is(err, ErrRefused) {
		t.Errorf("the id of another caller gives %v", err)
	}
}

// Credentials can be there from an earlier call. The rows of this one still decide.
func TestAnIDThatIsNoLongerThereIsRefused(t *testing.T) {
	f := newFakeSTS(t)
	table := newFakeTable(t, row("LOGIN#i#ann", "ACCT#1"))
	a := newAccounts(t, table, f, oneAccount())
	ctx := context.Background()
	for range 2 {
		_, caller, err := a.read(ctx, login("i", "ann"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := caller.Config(ctx, "1"); err != nil {
			t.Fatal(err)
		}
	}
	if f.calls() != 1 || len(table.requests) != 2 {
		t.Errorf("%d calls of STS and %d queries, want 1 and 2", f.calls(), len(table.requests))
	}
	table.rows = nil
	ids, caller, err := a.read(ctx, login("i", "ann"))
	if err != nil || ids.List() == nil || len(ids.List()) != 0 {
		t.Fatalf("with no rows: %v, %v", ids.List(), err)
	}
	if _, err := caller.Config(ctx, "1"); !errors.Is(err, ErrRefused) {
		t.Errorf("an id that is gone gives %v", err)
	}
}

func TestWhichRowsHoldAnID(t *testing.T) {
	now := time.Now()
	ann := func(id string) map[string]string { return row("LOGIN#i#ann", "ACCT#"+id) }
	for name, c := range map[string]struct {
		row  map[string]string
		want bool
	}{
		"kept for good":          {ann("b"), true},
		"expires later":          {until(now.Add(time.Hour), ann("b")), true},
		"expired":                {until(now.Add(-time.Hour), ann("b")), false},
		"expires now":            {until(now, ann("b")), false},
		"no id":                  {ann(""), false},
		"something of the id":    {ann("b#NOTE"), false},
		"a wildcard":             {ann("b*"), false},
		"one character of any":   {ann("?"), false},
		"a variable of IAM's":    {ann("${aws:username}"), false},
		"a letter outside ASCII": {ann("é"), false},
		"a folder above":         {ann(".."), false},
		"too long":               {ann(strings.Repeat("b", 257)), false},
		"as long as it may be":   {ann(strings.Repeat("b", 256)), true},
		"another sort of row":    {row("LOGIN#i#ann", "ACCOUNT#b"), false},
	} {
		t.Run(name, func(t *testing.T) {
			table := newFakeTable(t, ann("a"), c.row, ann("z"))
			a := newAccounts(t, table, newFakeSTS(t), oneAccount())
			a.reader.reader.now = func() time.Time { return now }
			ids, _, err := a.read(context.Background(), login("i", "ann"))
			if err != nil {
				t.Fatal(err)
			}
			if got := ids.List(); len(got) != map[bool]int{true: 3, false: 2}[c.want] || !slices.Contains(got, "a") || !slices.Contains(got, "z") {
				t.Errorf("ids = %q", got)
			}
		})
	}
}

// A separator of any limit that uses the ids cannot be in one: they share the list.
func TestAnIDFitsEveryLimit(t *testing.T) {
	f := newFakeSTS(t)
	table := newFakeTable(t, row("LOGIN#i#ann", "ACCT#a"), row("LOGIN#i#ann", "ACCT#b/c"))
	a := newAccounts(t, table, f, oneAccount())
	if ids, _, _ := a.read(context.Background(), login("i", "ann")); !slices.Equal(ids.List(), []string{"a", "b/c"}) {
		t.Errorf("ids = %q", ids.List())
	}
	files := Limit{Name: "files", Policy: `{"Statement":{"Resource":"b/${account}/*"}}`, Values: []Value{RowID("account")}}
	if _, err := newByRow(files, a.reader, &baseCredentials, f.endpoint); err != nil {
		t.Fatal(err)
	}
	if ids, _, _ := a.read(context.Background(), login("i", "ann")); !slices.Equal(ids.List(), []string{"a"}) {
		t.Errorf("ids = %q", ids.List())
	}
}

func TestEveryPageIsRead(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	var rows []map[string]string
	var want []string
	for i := range 25 {
		r := row("LOGIN#i#ann", fmt.Sprintf("ACCT#%02d", i))
		if i >= 5 && i < 15 { // some pages have only these, so they are empty
			r = until(past, r)
		} else {
			want = append(want, fmt.Sprintf("%02d", i))
		}
		rows = append(rows, r)
	}
	table := newFakeTable(t, rows...)
	table.pageSize = 3
	ids, _, err := newAccounts(t, table, newFakeSTS(t), oneAccount()).read(context.Background(), login("i", "ann"))
	if err != nil || !slices.Equal(ids.List(), want) || len(table.requests) != 9 {
		t.Errorf("%q in %d queries, %v", ids.List(), len(table.requests), err)
	}
}

func TestTooManyIDsAreAnErrorAndNotAShorterList(t *testing.T) {
	var rows []map[string]string
	for i := range maxIDs + 1 {
		rows = append(rows, row("LOGIN#i#ann", fmt.Sprintf("ACCT#%04d", i)))
	}
	for n, ok := range map[int]bool{maxIDs: true, maxIDs + 1: false} {
		ids, _, err := newAccounts(t, newFakeTable(t, rows[:n]...), newFakeSTS(t), oneAccount()).read(context.Background(), login("i", "ann"))
		if ok != (err == nil) || errors.Is(err, ErrRefused) || ok && len(ids.List()) != n {
			t.Errorf("%d rows give %v", n, err)
		}
	}
}

// Whoever the callers are, no two of them have one partition key: a value that could make it so
// is refused, before anything is asked of AWS.
func TestNoTwoCallersShareAPartition(t *testing.T) {
	table := newFakeTable(t)
	a := newAccounts(t, table, newFakeSTS(t), oneAccount())
	parts := []string{"a", "b", "a#b", "#", "#a", "a#", "", "ab", "a\"b", `a\`, `\u0061`, "https://i.example/x", "a*", "*", "?", "$", "${token.sub}", "é", "a\nb", ".", strings.Repeat("x", 257)}
	callers := map[string]string{}
	for _, iss := range parts {
		for _, sub := range parts {
			who := fmt.Sprintf("%q %q", iss, sub)
			before := len(table.requests)
			_, _, err := a.read(context.Background(), login(iss, sub))
			if strings.ContainsAny(iss+sub, "#*?$\n") || strings.Contains(iss+sub, "é") || iss == "" || sub == "" || iss == "." || sub == "." || len(iss) > 256 || len(sub) > 256 {
				if !errors.Is(err, ErrRefused) || len(table.requests) != before {
					t.Errorf("%s: %v, after %d queries", who, err, len(table.requests)-before)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s: %v", who, err)
				continue
			}
			key := table.requests[before].ExpressionAttributeValues[":partition"]["S"]
			if key != "LOGIN#"+iss+"#"+sub {
				t.Errorf("%s has the key %q", who, key)
			}
			if other, twice := callers[key]; twice {
				t.Errorf("%s and %s have one key", other, who)
			}
			callers[key] = who
		}
	}
	if len(callers) != 49 {
		t.Errorf("%d callers had a key", len(callers))
	}
}

func TestARefusedCallerOfRows(t *testing.T) {
	const secret = "caller-value-7"
	table := newFakeTable(t, row("LOGIN#i#ann", "ACCT#1"))
	withUser := Limit{Name: "notes", Policy: `{"Statement":{"Resource":"x/${account}/${user}"}}`, Values: []Value{RowID("account"), JWTClaim("user", "user")}}
	a := newAccounts(t, table, newFakeSTS(t), withUser)
	_, _, err := a.read(context.Background(), login("i", secret+"#x"))
	if !errors.Is(err, ErrRefused) || len(table.requests) != 0 {
		t.Errorf("%v, after %d queries", err, len(table.requests))
	}
	checkText(t, err, secret, `"token.sub"`)
	if _, _, err = a.read(context.Background(), apiRequest{}); !errors.Is(err, ErrRefused) {
		t.Errorf("a request with no token gives %v", err)
	}
	// Another value of the limit is checked before the handler runs, too.
	if _, _, err = a.read(context.Background(), login("i", "ann")); !errors.Is(err, ErrRefused) {
		t.Errorf("a caller with no other value gives %v", err)
	}
	_, caller, err := a.read(context.Background(), jwtRequest(map[string]string{"iss": "i", "sub": "ann", "user": "u"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := caller.Config(context.Background(), "1"); err != nil {
		t.Error(err)
	}
}

func TestDynamoDBFails(t *testing.T) {
	const secret = "caller-value-7"
	jsonAnswer := func(status int, body string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/x-amz-json-1.0")
			w.WriteHeader(status)
			fmt.Fprint(w, body)
		}
	}
	for name, c := range map[string]struct {
		answer func(http.ResponseWriter, *http.Request)
		says   []string
	}{
		"denied":       {jsonAnswer(400, `{"__type":"com.amazon.coral.service#AccessDeniedException","Message":"no: LOGIN#i#`+secret+`"}`), []string{"AccessDeniedException", "400", "req-7", "connection to the table"}},
		"throttled":    {jsonAnswer(400, `{"__type":"ThrottlingException","message":"`+secret+`"}`), []string{"ThrottlingException"}},
		"broken":       {jsonAnswer(500, secret), []string{"500"}},
		"not JSON":     {jsonAnswer(200, `{"Items": [`+secret), nil},
		"another row":  {jsonAnswer(200, `{"Items": [{"Sort": {"S": "`+secret+`"}}]}`), []string{"not asked for"}},
		"not a text":   {jsonAnswer(200, `{"Items": [{"Sort": {"N": "1"}}]}`), []string{"not asked for"}},
		"no sort key":  {jsonAnswer(200, `{"Items": [{}]}`), []string{"not asked for"}},
		"disconnected": {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			table := newFakeTable(t)
			table.answer = c.answer
			ids, _, err := newAccounts(t, table, newFakeSTS(t), oneAccount()).read(context.Background(), login("i", secret))
			if errors.Is(err, ErrRefused) || ids != nil {
				t.Errorf("it counts as a refused caller, or one with %v", ids)
			}
			checkText(t, err, secret, append(c.says, "dynamodb:Query")...)
		})
	}
	// Nor may a failure on a later page be a short list.
	table := newFakeTable(t, row("LOGIN#i#ann", "ACCT#1"), row("LOGIN#i#ann", "ACCT#2"))
	table.pageSize = 1
	a := newAccounts(t, table, newFakeSTS(t), oneAccount())
	calls := 0
	table.answer = func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls == 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		table.query(t, w, table.requests[len(table.requests)-1])
	}
	if ids, _, err := a.read(context.Background(), login("i", "ann")); err == nil || calls != 2 {
		t.Errorf("%v after %d queries", ids.List(), calls)
	}
}

func TestReadingRowsStopsWithTheInvocation(t *testing.T) {
	table := newFakeTable(t)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	table.answer = func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
		close(stopped)
	}
	_, _, err := newAccounts(t, table, newFakeSTS(t), oneAccount()).read(ctx, login("i", "ann"))
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrRefused) {
		t.Errorf("err = %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the query goes on")
	}
}

func TestNothingShowsTheIDsOfACaller(t *testing.T) {
	const secret, id = "caller-value-7", "account-id-8"
	table := newFakeTable(t, row("LOGIN#i#"+secret, "ACCT#"+id))
	f := newFakeSTS(t)
	a := newAccounts(t, table, f, oneAccount())
	recorder := tracetest.NewSpanRecorder()
	old := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(old) })

	ids, caller, err := a.read(context.Background(), login("i", secret))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := caller.Config(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%x"} {
		s := fmt.Sprintf(strings.Repeat(verb+" ", 6), ids, *ids, caller, *caller, a.reader, a.limiter)
		if strings.Contains(s, secret) || strings.Contains(s, id) || strings.Contains(s, "nobody-may-see") {
			t.Errorf("%s shows too much: %s", verb, s)
		}
	}
	table.answer = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"__type":"ValidationException","message":"no: %s %s"}`, secret, id)
	}
	if _, _, err := a.read(context.Background(), login("i", secret)); err == nil {
		t.Fatal("no error")
	}
	queries := 0
	for _, s := range recorder.Ended() {
		text := fmt.Sprintf("%s %v %v %v %v", s.Name(), s.Attributes(), s.Events(), s.Links(), s.Status())
		if strings.Contains(text, secret) || strings.Contains(text, id) || strings.Contains(text, "LOGIN") || strings.Contains(text, "ACCT") || strings.Contains(text, "demo-dev-core") {
			t.Errorf("a span says too much: %s", text)
		}
		if s.Name() == "DynamoDB.Query" {
			queries++
		}
	}
	if queries != 2 {
		t.Errorf("%d spans of queries, want 2", queries)
	}
}

func TestRowsThatCannotBe(t *testing.T) {
	t.Setenv("AWS_REGION", "ap-southeast-2")
	t.Setenv("CORE_TABLE_NAME", "core")
	for name, c := range map[string]struct {
		change func(*Rows)
		says   string
	}{
		"a letter before a value":   {func(r *Rows) { r.Partition = "LOGIN${token.iss}#${token.sub}" }, "letter or digit"},
		"a digit after a value":     {func(r *Rows) { r.Partition = "${token.iss}1#${token.sub}" }, "letter or digit"},
		"two values side by side":   {func(r *Rows) { r.Partition = "LOGIN#${token.iss}${token.sub}" }, "beside another"},
		"a wildcard after a value":  {func(r *Rows) { r.Partition = "LOGIN#${token.iss}#${token.sub}*" }, "wildcard"},
		"a wildcard elsewhere":      {func(r *Rows) { r.Partition = "LOGIN*#${token.iss}#${token.sub}" }, "wildcard"},
		"a value that is not used":  {func(r *Rows) { r.Partition = "LOGIN#${token.iss}" }, `"token.sub"`},
		"an unknown value":          {func(r *Rows) { r.Partition += "#${token.x}" }, "token.x"},
		"a variable":                {func(r *Rows) { r.Partition += "#${env:CORE_TABLE_NAME}" }, "environment"},
		"a $":                       {func(r *Rows) { r.Partition += "$" }, "$"},
		"a letter outside ASCII":    {func(r *Rows) { r.Partition += "é" }, "ASCII"},
		"nothing of the caller":     {func(r *Rows) { r.Partition, r.Values = "LOGIN", nil }, "no value"},
		"a value twice":             {func(r *Rows) { r.Values = append(r.Values, r.Values[0]) }, "twice"},
		"no start of the sort key":  {func(r *Rows) { r.Sort = "" }, "separates"},
		"a letter before the id":    {func(r *Rows) { r.Sort = "ACCT" }, "separates"},
		"a wildcard before the id":  {func(r *Rows) { r.Sort = "ACCT#*" }, "wildcard"},
		"a source of another input": {func(r *Rows) { r.Values[0] = InputField("token.iss", "iss") }, "HTTP event"},
		"a table with no name":      {func(r *Rows) { r.Table = "OTHER" }, "OTHER"},
	} {
		rows := accountRows()
		c.change(&rows)
		if _, err := newRowReader[apiRequest](rows, &baseCredentials); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := CheckRows[apiRequest](accountRows()); err != nil {
		t.Error(err)
	}
	if _, err := NewRowReader[apiRequest](accountRows()); err == nil || !strings.Contains(err.Error(), "TakeCredentials") {
		t.Errorf("without the credentials: %v", err)
	}
	t.Setenv("AWS_REGION", "")
	if _, err := newRowReader[apiRequest](accountRows(), &baseCredentials); err == nil || !strings.Contains(err.Error(), "AWS_REGION") {
		t.Errorf("without a region: %v", err)
	}
}

func TestOnlyALimitByRowTakesAnID(t *testing.T) {
	f := newFakeSTS(t)
	a := newAccounts(t, newFakeTable(t), f, oneAccount())
	t.Setenv("ORDERS_TABLE_ARN", "arn")
	two := Limit{Name: "two", Policy: `{"Statement":{"Resource":"x/${a}/${b}"}}`, Values: []Value{RowID("a"), RowID("b")}}
	none := Limit{Name: "none", Policy: `{"Statement":{"Resource":"x/${a}"}}`, Values: []Value{JWTClaim("a", "sub")}}
	for _, l := range []Limit{two, none} {
		if _, err := newByRow(l, a.reader, &baseCredentials, f.endpoint); err == nil {
			t.Errorf("%s: accepted", l.Name)
		}
	}
	if _, err := newByRow[apiRequest](oneAccount(), nil, &baseCredentials, f.endpoint); err == nil {
		t.Error("a limit by row has no rows")
	}
	// If such a value came to an ordinary limit, nobody would get anything.
	if _, err := configFor(limiterFor[apiRequest](t, f, oneAccount()), context.Background(), login("i", "ann")); !errors.Is(err, ErrRefused) {
		t.Errorf("%v", err)
	}
	for _, c := range []*RowCaller{nil, {}} {
		if _, err := c.Config(context.Background(), "1"); err == nil {
			t.Error("no caller at all gets credentials")
		}
	}
	if (*IDs)(nil).List() != nil || (&IDs{}).List() != nil {
		t.Error("no caller at all has ids")
	}
	if f.calls() != 0 {
		t.Errorf("STS had %d calls", f.calls())
	}
}

// A limit can have an id from the caller's rows and a variable of the path.
func TestAnIDBesideAVariableOfThePath(t *testing.T) {
	const partition = "LOGIN#email"
	table, sts := newFakeTable(t, row(partition, "ACCT#1")), newFakeSTS(t)
	t.Setenv("AWS_REGION", "ap-southeast-2")
	t.Setenv("CORE_TABLE_NAME", "demo-dev-core")
	where := accountRows()
	where.Partition, where.Values = "LOGIN#${role}", []Value{IAMRole("role")}
	reader, err := newRowReader[apiRequest](where, &baseCredentials, table.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	limit := Limit{Name: "one", Policy: `{"R":"A#${account}#M#${message}"}`, Values: []Value{RowID("account"), PathVariable("message", "id")}}
	limiter, err := newByRow(limit, reader, &baseCredentials, sts.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	a := accounts{reader, limiter}
	config := func(in apiRequest, id string) error {
		_, caller, err := a.read(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		_, err = caller.Config(context.Background(), id)
		return err
	}
	with := pathRequest("GET /m/{id}", map[string]string{"id": "m7"})
	if err := config(with, "1"); err != nil || sts.policies[0] != `{"R":"A#1#M#m7"}` {
		t.Errorf("%v, %v", err, sts.policies)
	}
	if err := config(with, "2"); !errors.Is(err, ErrRefused) {
		t.Errorf("another's id gives %v", err)
	}
	if err := config(pathRequest("GET /m", nil), "1"); err == nil || errors.Is(err, ErrRefused) {
		t.Errorf("a call without the variable gives %v", err)
	}
	if _, _, err := a.read(context.Background(), pathRequest("GET /m/{id}", map[string]string{"id": "*"})); !errors.Is(err, ErrRefused) {
		t.Errorf("a wildcard gives %v", err)
	}

	where.Partition, where.Values = "LOGIN#${id}", []Value{PathVariable("id", "id")}
	if err := CheckRows[apiRequest](where); err == nil || !strings.Contains(err.Error(), "path") {
		t.Errorf("rows by the path: %v", err)
	}
}
