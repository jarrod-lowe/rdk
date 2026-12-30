package httpapi

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/openapi"
)

// documentText makes an OpenAPI document of calls, each "<operationId> <method> <path>", with
// the function fn for each. One with " login" after it takes a login token, and has the
// function me. One with " open" is for anyone, and has the function pub.
func documentText(calls ...string) string {
	paths := map[string][]string{}
	var order []string
	login, anyone := "", ""
	for _, c := range calls {
		f := strings.Fields(c)
		var params []string
		for _, s := range strings.Split(f[2], "/") {
			if strings.HasPrefix(s, "{") {
				params = append(params, fmt.Sprintf("{ name: %s, in: path, required: true, schema: { type: string } }", strings.Trim(s, "{+}")))
			}
		}
		key := strings.ToLower(f[1])
		if f[1] == "ANY" {
			key = "x-amazon-apigateway-any-method"
		}
		if _, ok := paths[f[2]]; !ok {
			order = append(order, f[2])
		}
		text := fmt.Sprintf("    %s:\n      operationId: %s\n      responses: { \"200\": { description: d } }\n", key, f[0])
		if len(params) > 0 {
			text += "      parameters: [" + strings.Join(params, ", ") + "]\n"
		}
		if len(f) > 3 && f[3] == "open" {
			text += "      x-rdk-function: pub\n      security: [{ anyone: [] }]\n"
			anyone = ", anyone: { type: http, scheme: none, x-rdk-auth: open, description: Before a login }"
		} else if len(f) > 3 {
			text += "      x-rdk-function: me\n      security: [{ login: [api] }]\n"
			login = ", login: { type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people }"
		}
		paths[f[2]] = append(paths[f[2]], text)
	}
	out := `openapi: 3.1.0
info: { title: t, version: "1" }
x-rdk-function: fn
security: [{ aws: [] }]
components: { securitySchemes: { aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam }` + login + anyone + ` } }
paths:
`
	for _, p := range order {
		out += "  " + p + ":\n" + strings.Join(paths[p], "")
	}
	return out
}

func callsOf(t testing.TB, calls ...string) []openapi.Call {
	t.Helper()
	doc, err := openapi.Parse([]byte(documentText(calls...)), "api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return doc.Calls
}

// like is how IAM compares a resource with a pattern: a * is any text, slashes included.
func like(pattern, s string) bool {
	first, rest, star := strings.Cut(pattern, "*")
	if !strings.HasPrefix(s, first) {
		return false
	}
	s = s[len(first):]
	if !star {
		return s == ""
	}
	for i := range len(s) + 1 {
		if like(rest, s[i:]) {
			return true
		}
	}
	return false
}

// allows is IAM's answer, by its rules and not by anything in access.go.
func (a access) allows(request string) bool {
	matches := func(p string) bool { return like(p, request) }
	return slices.ContainsFunc(a.allow, matches) && !slices.ContainsFunc(a.deny, matches)
}

// takes says whether a call's own path fits a request's, by what the documentation says of
// routes.
func takes(call, path string) bool {
	want, have := strings.Split(call, "/"), strings.Split(path, "/")
	for i, w := range want {
		switch {
		case strings.HasSuffix(w, "+}"):
			return len(have) > i
		case i >= len(have), !strings.HasPrefix(w, "{") && w != have[i]:
			return false
		}
	}
	return len(want) == len(have)
}

// has says whether a request that goes to a call has the values that were asked for.
func has(call, path string, where map[string]string) bool {
	have := strings.Split(path, "/")
	for i, w := range strings.Split(call, "/") {
		if value, ok := where[strings.Trim(w, "{}")]; ok && strings.HasPrefix(w, "{") && have[i] != value {
			return false
		}
	}
	return true
}

// published is the call that rdk adds, which is open to anyone, so that no policy matters.
var published = openapi.Call{OperationID: "openapi.json", Method: "GET", Path: "/openapi.json", Auth: openapi.Auth{Check: openapi.AuthToken}}

// requests is every path of up to depth segments, of all the texts in the calls, the values
// and one more.
func requests(calls []openapi.Call, where map[string]string, depth int) []string {
	texts := []string{"zz"}
	for _, value := range where {
		texts = append(texts, value)
	}
	for _, c := range calls {
		for _, s := range strings.Split(c.Path, "/")[1:] {
			if s != "" && !strings.HasPrefix(s, "{") && !slices.Contains(texts, s) {
				texts = append(texts, s)
			}
		}
	}
	out, last := []string{"/"}, []string{""}
	for range depth {
		var next []string
		for _, p := range last {
			for _, s := range texts {
				next = append(next, p+"/"+s)
			}
		}
		out, last = append(out, next...), next
	}
	return out
}

// checkAccess tries every request against the policy. One that can only go to a call that was
// not asked for must be refused, and one that can only go to a call that was asked for let in.
// It returns how many were let in.
func checkAccess(t *testing.T, calls []openapi.Call, asked []string, where map[string]string, may access) int {
	t.Helper()
	in := 0
	calls = append(slices.Clone(calls), published)
	for _, path := range append(requests(calls[:len(calls)-1], where, 4), published.Path) {
		for _, method := range openapi.Methods {
			allowed := may.allows(method + path)
			if allowed {
				in++
			}
			var fits []openapi.Call
			for _, c := range calls {
				if (c.Method == method || c.Method == openapi.AnyMethod) && takes(c.Path, path) {
					fits = append(fits, c)
				}
			}
			if len(fits) == 0 {
				continue
			}
			// One that fits and that no other is more exact than, segment by segment and
			// then by method.
			best := slices.DeleteFunc(slices.Clone(fits), func(c openapi.Call) bool {
				return slices.ContainsFunc(fits, func(o openapi.Call) bool { return o.RouteKey() != c.RouteKey() && moreExact(o, c) })
			})
			if slices.ContainsFunc(best, func(c openapi.Call) bool {
				return c.Auth.Check == openapi.AuthToken || c.Auth.Check == openapi.AuthOpen
			}) {
				continue // it may go to a call that lets no role in, whatever the policy says
			}
			wanted := 0
			for _, c := range best {
				if slices.Contains(asked, c.OperationID) && has(c.Path, path, where) {
					wanted++
				}
			}
			if wanted == 0 && allowed {
				t.Errorf("%s%s is allowed, and goes to %s", method, path, best[0].OperationID)
			}
			if wanted == len(best) && !allowed {
				t.Errorf("%s%s is refused, and goes to %s", method, path, best[0].OperationID)
			}
			if wanted > 0 && wanted < len(best) && allowed {
				t.Errorf("%s%s is allowed, and may go to another call", method, path)
			}
		}
	}
	return in
}

func moreExact(a, b openapi.Call) bool {
	rank := func(s string) int {
		switch {
		case strings.HasSuffix(s, "+}"):
			return 2
		case strings.HasPrefix(s, "{"):
			return 1
		}
		return 0
	}
	x, y := strings.Split(a.Path, "/"), strings.Split(b.Path, "/")
	better := false
	for i := range min(len(x), len(y)) {
		if rank(x[i]) > rank(y[i]) {
			return false
		}
		better = better || rank(x[i]) < rank(y[i])
	}
	if better {
		return true
	}
	return len(x) >= len(y) && a.Method != openapi.AnyMethod && b.Method == openapi.AnyMethod
}

var mail = []string{
	"listThreads GET /threads", "countThreads GET /threads/count", "getThread GET /threads/{id}",
	"messages GET /threads/{id}/messages", "getMessage GET /threads/{id}/messages/{message}",
	"deleteThread DELETE /threads/{id}", "modify POST /threads:modify", "root GET /",
	"file GET /files/{path+}", "info GET /files/info", "hook ANY /hooks/{name}", "putHook PUT /hooks/{name}", "other ANY /{rest+}",
}

func TestAccessIsToTheCallsAskedForAndNoOther(t *testing.T) {
	calls := callsOf(t, mail...)
	for _, asked := range [][]string{
		{"listThreads"}, {"countThreads"}, {"getThread"}, {"messages"}, {"getMessage"}, {"deleteThread"}, {"modify"}, {"root"},
		{"file"}, {"info"}, {"hook"}, {"putHook"}, {"getThread", "countThreads"}, {"file", "info"},
		{"hook", "putHook"}, {"listThreads", "modify", "root"},
	} {
		may, stopped := accessTo(calls, asked, nil)
		if stopped != nil {
			t.Errorf("%v: %+v", asked, stopped)
			continue
		}
		if checkAccess(t, calls, asked, nil, may) == 0 {
			t.Errorf("%v: nothing is allowed", asked)
		}
	}
	// Every pair as well: either rdk says no, or the policy is right.
	refused := 0
	for i, a := range calls {
		for _, b := range calls[i+1:] {
			asked := []string{a.OperationID, b.OperationID}
			if may, stopped := accessTo(calls, asked, nil); stopped != nil {
				refused++
			} else {
				checkAccess(t, calls, asked, nil, may)
			}
		}
	}
	if refused > 24 {
		t.Errorf("%d pairs are refused", refused)
	}
	var all []string
	for _, c := range calls {
		all = append(all, c.OperationID)
	}
	may, stopped := accessTo(calls, all, nil)
	if stopped != nil {
		t.Fatalf("all: %+v", stopped)
	}
	checkAccess(t, calls, all, nil, may)
}

// Without a call that takes the rest, a call and one below it can be given together.
func TestACallAndOneBelowIt(t *testing.T) {
	calls := callsOf(t, mail[:7]...)
	for _, asked := range [][]string{{"getThread", "messages"}, {"getThread", "messages", "getMessage"}, {"messages", "getMessage"}} {
		may, stopped := accessTo(calls, asked, nil)
		if stopped != nil {
			t.Errorf("%v: %+v", asked, stopped)
			continue
		}
		checkAccess(t, calls, asked, nil, may)
	}
}

// A call with a login token needs no denial, as no role gets in there. The rest is as without.
func TestAccessBesideCallsWithLoginTokens(t *testing.T) {
	calls := callsOf(t, "getThread GET /threads/{id}", "countThreads GET /threads/count login", "messages GET /threads/{id}/messages login", "parts GET /threads/{id}/parts", "me ANY /me/{path+} login", "rest ANY /{path+}")
	for _, asked := range [][]string{{"getThread"}, {"parts"}} {
		may, stopped := accessTo(calls, asked, nil)
		if stopped != nil {
			t.Errorf("%v: %+v", asked, stopped)
			continue
		}
		if checkAccess(t, calls, asked, nil, may) == 0 {
			t.Errorf("%v: nothing is allowed", asked)
		}
		if slices.Contains(may.deny, "GET/threads/count") {
			t.Errorf("%v: %q is denied", asked, may.deny)
		}
	}
	// A call that takes the rest has one below it that needs no denial.
	below := callsOf(t, "me GET /me login", "rest ANY /{path+}")
	may, stopped := accessTo(below, []string{"rest"}, nil)
	if stopped != nil || len(may.deny) > 0 || checkAccess(t, below, []string{"rest"}, nil, may) == 0 {
		t.Errorf("%+v, %+v", may, stopped)
	}
	// Even if it is asked for, which CheckConnection refuses.
	if may, _ := accessTo(calls, []string{"countThreads"}, nil); len(may.allow) > 0 {
		t.Errorf("a role is allowed %q", may.allow)
	}
}

// An open call needs no denial and no leave, as AWS asks no policy about it. It changes nothing of
// what a role may do besides.
func TestAccessBesideOpenCalls(t *testing.T) {
	calls := callsOf(t, "getThread GET /threads/{id}", "countThreads GET /threads/count open", "messages GET /threads/{id}/messages open", "parts GET /threads/{id}/parts", "rest ANY /{path+}")
	for _, asked := range [][]string{{"getThread"}, {"parts"}, {"rest"}} {
		may, stopped := accessTo(calls, asked, nil)
		if asked[0] == "rest" {
			if stopped == nil {
				t.Errorf("%v can be told from the calls for roles below it: %+v", asked, may)
			}
			continue
		}
		if stopped != nil {
			t.Errorf("%v: %+v", asked, stopped)
			continue
		}
		if checkAccess(t, calls, asked, nil, may) == 0 {
			t.Errorf("%v: nothing is allowed", asked)
		}
		if slices.Contains(may.deny, "GET/threads/count") {
			t.Errorf("%v: %q is denied", asked, may.deny)
		}
	}
	// A denial of this one would block the call that takes the rest, so none may be asked for.
	below := callsOf(t, "status GET /{name} open", "rest ANY /{path+}")
	may, stopped := accessTo(below, []string{"rest"}, nil)
	if stopped != nil || len(may.deny) > 0 || checkAccess(t, below, []string{"rest"}, nil, may) == 0 {
		t.Errorf("%+v, %+v", may, stopped)
	}
	// Even if it is asked for: a role gets no leave for it.
	if may, _ := accessTo(calls, []string{"countThreads"}, nil); len(may.allow) > 0 {
		t.Errorf("a role is allowed %q", may.allow)
	}
}

// With a value for a variable, a role may make the call with that value only: not with another,
// not with one more segment, and not a call beside it.
func TestAccessWithAValueForAVariable(t *testing.T) {
	calls := callsOf(t, "prepare POST /messages/{type}", "count GET /messages/{type}/count", "one GET /messages/{type}/{id}",
		"parts GET /messages/{type}/{id}/parts", "latest GET /messages/latest/{id}", "any ANY /messages/{type}/{id}", "login PUT /messages/{type}/{id} login", "rest ANY /{path+}")
	where := map[string]string{"type": "email"}
	for _, tt := range []struct{ asked, allow, deny []string }{
		{[]string{"prepare"}, []string{"POST/messages/email"}, nil},
		{[]string{"count"}, []string{"GET/messages/email/count"}, nil},
		{[]string{"one"}, []string{"GET/messages/email/*"}, []string{"GET/messages/email/*/*", "GET/messages/*/count", "*%2F*", "*%2f*"}},
		{[]string{"parts"}, []string{"GET/messages/email/*/parts"}, []string{"GET/messages/email/*/*/parts", "*%2F*", "*%2f*"}},
		{[]string{"prepare", "count"}, []string{"GET/messages/email/count", "POST/messages/email"}, nil},
	} {
		may, stopped := accessTo(calls, tt.asked, where)
		if stopped != nil || !slices.Equal(may.allow, tt.allow) || !slices.Equal(may.deny, tt.deny) {
			t.Errorf("%v: allow %q, deny %q, %+v", tt.asked, may.allow, may.deny, stopped)
		}
		if checkAccess(t, calls, tt.asked, where, may) == 0 {
			t.Errorf("%v: nothing is allowed", tt.asked)
		}
	}
	for request, want := range map[string]bool{
		"POST/messages/email": true, "POST/messages/push": false, "POST/messages/email/x": false, "POST/messages/": false, "POST/messages/emails": false,
		"POST/messages/email%2Fx": false, "POST/messages/push/email": false, "GET/messages/email": false, "POST/messages/Email": false,
	} {
		may, _ := accessTo(calls, []string{"prepare"}, where)
		if may.allows(request) != want {
			t.Errorf("%s: %v", request, !want)
		}
	}
}

// Every API of up to three of these paths, whichever of its calls are asked for: either rdk
// says no, or the policy is right. A path with the value itself, one with the variable at
// another place and one that takes the rest are among them, which are the ways to overlap.
func TestAValueInEverySmallAPI(t *testing.T) {
	paths := []string{"GET /a/{type}", "GET /a/email", "GET /{type}/{id}", "GET /a/{type}/{id}", "GET /a/{type}/count", "GET /a/email/{id}",
		"GET /{id}/{type}/{part}", "GET /{type}/{rest+}", "GET /{id}/{type}/{rest+}", "ANY /{rest+}", "ANY /a/{type}", "GET /a/email login", "GET /{type}"}
	where := map[string]string{"type": "email"}
	made, refused := 0, 0
	try := func(chosen ...int) {
		var lines []string
		for _, i := range chosen {
			lines = append(lines, fmt.Sprintf("call%d %s", i, paths[i]))
		}
		doc, err := openapi.Parse([]byte(documentText(lines...)), "api/openapi.yaml")
		if err != nil {
			return // such as two paths that differ only in the name of a variable
		}
		for set := 1; set < 1<<len(doc.Calls); set++ {
			var asked []string
			for i, c := range doc.Calls {
				if set>>i&1 == 1 {
					asked = append(asked, c.OperationID)
				}
			}
			if misfitOf(doc.Calls, asked, where) != nil || slices.ContainsFunc(doc.Calls, func(c openapi.Call) bool {
				return c.Auth.Check == openapi.AuthToken && slices.Contains(asked, c.OperationID)
			}) {
				continue
			}
			may, stopped := accessTo(doc.Calls, asked, where)
			if stopped != nil {
				refused++
				continue
			}
			made++
			before := t.Failed()
			if checkAccess(t, doc.Calls, asked, where, may) == 0 {
				t.Errorf("nothing is allowed")
			}
			if t.Failed() && !before {
				t.Fatalf("%q, of which %v: %+v", lines, asked, may)
			}
		}
	}
	for i := range paths {
		try(i)
		for j := range i {
			try(j, i)
			for k := range j {
				try(k, j, i)
			}
		}
	}
	t.Logf("%d policies, and %d that rdk refuses", made, refused)
	if made < 300 || refused < 10 || refused > made/2 {
		t.Errorf("there are %d policies and %d refused, so this test shows little", made, refused)
	}
}

func TestAValueThatCannotBeToldApart(t *testing.T) {
	email := map[string]string{"type": "email"}
	for name, tt := range map[string]struct {
		calls []string
		where map[string]string
		want  blocked
	}{
		"a call of its own":        {[]string{"a GET /x/{type}", "b GET /x/email"}, email, blocked{"b", "a", true}},
		"a call for logins":        {[]string{"a GET /x/{type}", "b GET /x/email login"}, email, blocked{"b", "a", true}},
		"the API's document":       {[]string{"a GET /{type}"}, map[string]string{"type": "openapi.json"}, blocked{"", "a", true}},
		"other values of the call": {[]string{"a GET /{id}/{type}/{rest+}"}, email, blocked{"a", "a", false}},
		"a call beside it":         {[]string{"a GET /{id}/{type}/y", "b GET /z/{id}/{part}"}, email, blocked{"b", "a", false}},
	} {
		_, stopped := accessTo(callsOf(t, tt.calls...), []string{"a"}, tt.where)
		if stopped == nil || *stopped != tt.want {
			t.Errorf("%s: %+v", name, stopped)
		}
	}
	// With a method of its own only a part of a call is gone.
	calls := callsOf(t, "a ANY /x/{type}", "b GET /x/email")
	may, stopped := accessTo(calls, []string{"a"}, email)
	if stopped != nil || !may.allows("PUT/x/email") || may.allows("GET/x/email") {
		t.Errorf("%+v, %+v", may, stopped)
	}
}

func TestTheTextOfAnAccess(t *testing.T) {
	calls := callsOf(t, mail...)
	for _, tt := range []struct {
		asked       []string
		allow, deny []string
	}{
		{[]string{"listThreads"}, []string{"GET/threads"}, nil},
		{[]string{"root"}, []string{"GET/"}, nil},
		{[]string{"getThread"}, []string{"GET/threads/*"}, []string{"GET/threads/*/*", "GET/threads/count", "*%2F*", "*%2f*"}},
		{[]string{"getThread", "countThreads"}, []string{"GET/threads/count", "GET/threads/*"}, []string{"GET/threads/*/*", "*%2F*", "*%2f*"}},
		{[]string{"file"}, []string{"GET/files/*"}, []string{"GET/files/info"}},
	} {
		may, stopped := accessTo(calls, tt.asked, nil)
		if stopped != nil || !slices.Equal(may.allow, tt.allow) || !slices.Equal(may.deny, tt.deny) {
			t.Errorf("%v: allow %q, deny %q, %+v", tt.asked, may.allow, may.deny, stopped)
		}
	}
	if may, _ := accessTo(calls, []string{"hook"}, nil); len(may.allow) != 6 || slices.Contains(may.allow, "PUT/hooks/*") {
		t.Errorf("a call with any method has %q", may.allow)
	}
}

// A slash in the value of a variable, sent as an escape, is not a way round a denial.
func TestAnEscapedSlashIsRefused(t *testing.T) {
	may, _ := accessTo(callsOf(t, mail...), []string{"getThread"}, nil)
	for request, want := range map[string]bool{"GET/threads/a": true, "GET/threads/a%2Fmessages": false, "GET/threads/a%2fmessages": false, "GET/threads/a/messages": false, "GET/threads/count": false} {
		if may.allows(request) != want {
			t.Errorf("%s: %v", request, !want)
		}
	}
}

func TestCallsThatCannotBeToldApart(t *testing.T) {
	for name, tt := range map[string]struct {
		calls  []string
		asked  []string
		others []string
	}{
		"paths that are partly the same": {[]string{"a GET /x/{id}/y", "b GET /x/z/{id}"}, []string{"a"}, []string{"b"}},
		"one below another, and a rest":  {mail, []string{"getThread", "messages"}, []string{"other"}},
		"a rest with a more exact call":  {[]string{"a GET /{rest+}", "b GET /x/{id}"}, []string{"a"}, []string{"b"}},
	} {
		_, stopped := accessTo(callsOf(t, tt.calls...), tt.asked, nil)
		if stopped == nil || !slices.Contains(tt.others, stopped.other) || !slices.Contains(tt.asked, stopped.call) {
			t.Errorf("%s: %+v", name, stopped)
		}
	}
}

func TestALargeAPIIsQuick(t *testing.T) {
	var calls, asked []string
	for i := range 99 { // near the most that a document can have
		calls = append(calls, fmt.Sprintf("list%d GET /things%d", i, i), fmt.Sprintf("get%d GET /things%d/{id}", i, i), fmt.Sprintf("part%d GET /things%d/{id}/parts/{part}", i, i))
		if i < 20 {
			asked = append(asked, fmt.Sprintf("get%d", i))
		}
	}
	start := time.Now()
	may, stopped := accessTo(callsOf(t, calls...), asked, nil)
	if stopped != nil || len(may.allow) != 20 {
		t.Errorf("%d, %+v", len(may.allow), stopped)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("it took %v", took)
	}
}
