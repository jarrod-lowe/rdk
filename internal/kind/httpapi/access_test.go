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
// function me.
func documentText(calls ...string) string {
	paths := map[string][]string{}
	var order []string
	login := ""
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
		if len(f) > 3 {
			text += "      x-rdk-function: me\n      security: [{ login: [api] }]\n"
			login = ", login: { type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people }"
		}
		paths[f[2]] = append(paths[f[2]], text)
	}
	out := `openapi: 3.1.0
info: { title: t, version: "1" }
x-rdk-function: fn
security: [{ aws: [] }]
components: { securitySchemes: { aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam }` + login + ` } }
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

// requests is every path of up to depth segments, of all the texts in the calls and one more.
func requests(calls []openapi.Call, depth int) []string {
	texts := []string{"zz"}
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
func checkAccess(t *testing.T, calls []openapi.Call, asked []string, may access) int {
	t.Helper()
	in := 0
	for _, path := range requests(calls, 4) {
		for _, method := range methods {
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
			if slices.ContainsFunc(best, func(c openapi.Call) bool { return c.Auth.Check == openapi.AuthToken }) {
				continue // it may go to a call that lets no role in, whatever the policy says
			}
			wanted := 0
			for _, c := range best {
				if slices.Contains(asked, c.OperationID) {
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
		may, stopped := accessTo(calls, asked)
		if stopped != nil {
			t.Errorf("%v: %+v", asked, stopped)
			continue
		}
		if checkAccess(t, calls, asked, may) == 0 {
			t.Errorf("%v: nothing is allowed", asked)
		}
	}
	// Every pair as well: either rdk says no, or the policy is right.
	refused := 0
	for i, a := range calls {
		for _, b := range calls[i+1:] {
			asked := []string{a.OperationID, b.OperationID}
			if may, stopped := accessTo(calls, asked); stopped != nil {
				refused++
			} else {
				checkAccess(t, calls, asked, may)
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
	may, stopped := accessTo(calls, all)
	if stopped != nil {
		t.Fatalf("all: %+v", stopped)
	}
	checkAccess(t, calls, all, may)
}

// Without a call that takes the rest, a call and one below it can be given together.
func TestACallAndOneBelowIt(t *testing.T) {
	calls := callsOf(t, mail[:7]...)
	for _, asked := range [][]string{{"getThread", "messages"}, {"getThread", "messages", "getMessage"}, {"messages", "getMessage"}} {
		may, stopped := accessTo(calls, asked)
		if stopped != nil {
			t.Errorf("%v: %+v", asked, stopped)
			continue
		}
		checkAccess(t, calls, asked, may)
	}
}

// A call with a login token needs no denial, as no role gets in there. The rest is as without.
func TestAccessBesideCallsWithLoginTokens(t *testing.T) {
	calls := callsOf(t, "getThread GET /threads/{id}", "countThreads GET /threads/count login", "messages GET /threads/{id}/messages login", "parts GET /threads/{id}/parts", "me ANY /me/{path+} login", "rest ANY /{path+}")
	for _, asked := range [][]string{{"getThread"}, {"parts"}} {
		may, stopped := accessTo(calls, asked)
		if stopped != nil {
			t.Errorf("%v: %+v", asked, stopped)
			continue
		}
		if checkAccess(t, calls, asked, may) == 0 {
			t.Errorf("%v: nothing is allowed", asked)
		}
		if slices.Contains(may.deny, "GET/threads/count") {
			t.Errorf("%v: %q is denied", asked, may.deny)
		}
	}
	// A call that takes the rest has one below it that needs no denial.
	below := callsOf(t, "me GET /me login", "rest ANY /{path+}")
	may, stopped := accessTo(below, []string{"rest"})
	if stopped != nil || len(may.deny) > 0 || checkAccess(t, below, []string{"rest"}, may) == 0 {
		t.Errorf("%+v, %+v", may, stopped)
	}
	// Even if it is asked for, which CheckConnection refuses.
	if may, _ := accessTo(calls, []string{"countThreads"}); len(may.allow) > 0 {
		t.Errorf("a role is allowed %q", may.allow)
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
		may, stopped := accessTo(calls, tt.asked)
		if stopped != nil || !slices.Equal(may.allow, tt.allow) || !slices.Equal(may.deny, tt.deny) {
			t.Errorf("%v: allow %q, deny %q, %+v", tt.asked, may.allow, may.deny, stopped)
		}
	}
	if may, _ := accessTo(calls, []string{"hook"}); len(may.allow) != 6 || slices.Contains(may.allow, "PUT/hooks/*") {
		t.Errorf("a call with any method has %q", may.allow)
	}
}

// A slash in the value of a variable, sent as an escape, is not a way round a denial.
func TestAnEscapedSlashIsRefused(t *testing.T) {
	may, _ := accessTo(callsOf(t, mail...), []string{"getThread"})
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
		_, stopped := accessTo(callsOf(t, tt.calls...), tt.asked)
		if stopped == nil || !slices.Contains(tt.others, stopped.other) || !slices.Contains(tt.asked, stopped.call) {
			t.Errorf("%s: %+v", name, stopped)
		}
	}
}

func TestALargeAPIIsQuick(t *testing.T) {
	var calls, asked []string
	for i := range 100 {
		calls = append(calls, fmt.Sprintf("list%d GET /things%d", i, i), fmt.Sprintf("get%d GET /things%d/{id}", i, i), fmt.Sprintf("part%d GET /things%d/{id}/parts/{part}", i, i))
		if i < 20 {
			asked = append(asked, fmt.Sprintf("get%d", i))
		}
	}
	start := time.Now()
	may, stopped := accessTo(callsOf(t, calls...), asked)
	if stopped != nil || len(may.allow) != 20 {
		t.Errorf("%d, %+v", len(may.allow), stopped)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("it took %v", took)
	}
}
