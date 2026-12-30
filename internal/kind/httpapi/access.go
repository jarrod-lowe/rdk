package httpapi

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/openapi"
)

// access is what a consumer's role has to say so that it can make the calls it asks for, and
// no other call of the API. Each is METHOD/path, as in the ARN that AWS checks.
type access struct {
	allow, deny []string
}

// blocked is why there is no such access: other cannot be denied without denying a request
// that is for call. If the two are one call, it is the one with other values than where has.
// Or, if never is set, every request for call goes to other, which is "" for the API's own
// document.
type blocked struct {
	other, call string
	never       bool
}

// accessTo works out the access to the calls with the ids in asked.
//
// A * in an IAM policy matches any text, slashes included, and a variable in a path only one
// segment. So the permission for GET /threads/{id} also covers GET /threads/a/messages, and
// GET /threads/count, which may be other calls. Each has to be denied, unless it was asked for
// too. A denial has a * for each variable as well, so it can reach too far itself. That is
// what blocked is for: a permission that does less than it says is an error, and one that
// does more is not made.
//
// A call that takes a login token lets no role in, whatever its policy says, and the API's own
// document is for anyone. So neither needs a denial. Tests may ask for the first, and get no
// permission for it: they have a token (DD-49). Both still have their part in which call a
// request goes to. The same goes for a call that is open to anyone, here or in another project's API: AWS
// asks no policy about it. One that asks for something else may let a role in, so it is denied.
//
// A variable that where has a value for has that text in the permission. Such a call is two
// routes here: one with the text, which was asked for, and one with any value, which was not.
//
// What each request goes to is searched for and not guessed: see search.
//
// Another project's API can have a document for each type of environment, and the policy is one
// for all of them. others are the calls of the other copies, which each have the calls that are
// asked for. A call in any copy is denied, so in an environment that does not have it, a request
// that looks like it is refused too. That is only an error if it is so in every copy.
func accessTo(calls []openapi.Call, asked []string, where map[string]string, others ...[]openapi.Call) (access, *blocked) {
	type at struct {
		copy int
		call string
	}
	var out access
	copies := append([][]openapi.Call{calls}, others...)
	slashes := false
	unreached := map[at]*blocked{} // nothing goes to the call with those values
	reached := map[at]bool{}
	for _, method := range openapi.Methods { // IAM has no way to say "any but these"
		var allow, deny [][]token
		sets := make([][]route, len(copies))
		for i, calls := range copies {
			routes := routesFor(calls, asked, where, method)
			sets[i] = routes
			for _, r := range routes {
				if !r.asked {
					continue
				}
				if text := arn(method, r.path); !slices.Contains(out.allow, text) {
					allow = append(allow, r.path)
					out.allow = append(out.allow, text)
				}
				if !r.narrowed {
					continue
				}
				if search(routes, r.path, nil, func(o route) bool { return o.id == r.id }) != nil {
					reached[at{i, r.id}] = true
				} else if o := search(routes, r.path, nil, func(route) bool { return true }); o != nil {
					unreached[at{i, r.id}] = &blocked{other: o.id, call: r.id, never: true}
				}
			}
		}
		if len(allow) == 0 {
			continue
		}
		// First, one more segment where a variable takes one. What it reaches is nothing that
		// was asked for, whether or not the API has a call there today.
		for _, path := range allow {
			for i, t := range path {
				if t.kind != oneSegment {
					continue
				}
				slashes = true
				longer := slices.Insert(slices.Clone(path), i, token{kind: anySegments})
				longer[i+1].kind = anySegments
				if !slices.ContainsFunc(sets, func(routes []route) bool {
					return search(routes, longer, nil, func(r route) bool { return r.asked }) != nil
				}) {
					deny = append(deny, longer)
				}
			}
		}
		// Then each other call that is still in reach.
		for {
			var found *route
			for i := 0; i < len(allow)*len(sets) && found == nil; i++ {
				found = search(sets[i%len(sets)], allow[i/len(sets)], deny, func(r route) bool { return r.signed && !r.asked })
			}
			if found == nil {
				break
			}
			if hit := searchAll(sets, found.path, nil, func(r route) bool { return r.asked }); hit != nil {
				return access{}, &blocked{other: found.id, call: hit.id}
			}
			deny = append(deny, found.path)
		}
		for _, path := range deny {
			out.deny = append(out.deny, arn(method, path))
		}
	}
	for i, calls := range copies {
		for _, c := range calls {
			if stopped := unreached[at{i, c.OperationID}]; stopped != nil && !reached[at{i, c.OperationID}] {
				return access{}, stopped
			}
		}
	}
	// A slash in a variable's value can also come as an escape. Whether AWS compares the path
	// as it came or decoded is not documented, so neither gets through.
	if slashes {
		out.deny = append(out.deny, "*%2F*", "*%2f*")
	}
	return out, nil
}

// otherText stands for a segment that is in no path of the document, where it could not be.
const otherText = "\x00"

type tokenKind int

const (
	fixedText   tokenKind = iota
	oneSegment            // {id}
	anySegments           // {path+}; one or more. A * in a policy is this, too.
)

// token is one part of a path, or of a pattern in a policy.
type token struct {
	kind tokenKind
	text string
}

// route is a call as it looks to a request with one method.
type route struct {
	id       string
	path     []token
	own      []token // the call's path as the API has it, which says which of two calls gets a request
	any      bool    // it takes any method
	signed   bool    // a role can make it, or perhaps can
	asked    bool    // which is only true of one that a role can make
	narrowed bool    // path has the values that were asked for in place of variables of own
}

// routesFor is the calls that a request with the method can go to. One with any method does
// not get the requests that another call with the same path takes.
func routesFor(calls []openapi.Call, asked []string, where map[string]string, method string) []route {
	own := map[string]bool{}
	for _, c := range calls {
		if c.Method == method {
			own[c.Path] = true
		}
	}
	var out []route
	if method == "GET" && !slices.ContainsFunc(calls, func(c openapi.Call) bool {
		return c.Path == openapi.PublishedPath && (c.Method == method || c.Method == openapi.AnyMethod) // of an API that is not rdk's
	}) {
		path := tokens(openapi.PublishedPath, nil)
		out = append(out, route{path: path, own: path}) // see aws_apigatewayv2_route.document
	}
	for _, c := range calls {
		any := c.Method == openapi.AnyMethod
		if c.Method == method || any && !own[c.Path] {
			signed := c.Auth.Check != openapi.AuthToken && c.Auth.Check != openapi.AuthOpen && c.Auth.Unknown != openapi.UnknownOpen
			path := tokens(c.Path, nil)
			r := route{id: c.OperationID, path: path, own: path, any: any, signed: signed, asked: signed && slices.Contains(asked, c.OperationID)}
			if narrow := tokens(c.Path, where); r.asked && !slices.Equal(narrow, path) {
				some := r
				some.path, some.narrowed = narrow, true
				out = append(out, some)
				r.asked = false
			}
			out = append(out, r)
		}
	}
	return out
}

// tokens is a path's parts, with the text that where has for a variable of one segment in place
// of it.
func tokens(path string, where map[string]string) []token {
	var out []token
	for part := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
		switch {
		case strings.HasSuffix(part, "+}"):
			out = append(out, token{kind: anySegments})
		case strings.HasPrefix(part, "{"):
			if text, ok := where[strings.Trim(part, "{}")]; ok {
				out = append(out, token{text: text})
			} else {
				out = append(out, token{kind: oneSegment})
			}
		default:
			out = append(out, token{text: part})
		}
	}
	return out
}

// arn is the end of an ARN that matches the path, with a * for each variable. The API's own
// text has no wildcard: see openapi's rule for a path.
func arn(method string, path []token) string {
	parts := make([]string, len(path))
	for i, t := range path {
		parts[i] = t.text
		if t.kind != fixedText {
			parts[i] = "*"
		}
	}
	return method + "/" + strings.Join(parts, "/")
}

// pattern is what a path matches as an ARN in a policy, where a variable is a * and takes
// more than one segment, too.
func pattern(path []token) []token {
	out := slices.Clone(path)
	for i := range out {
		if out[i].kind == oneSegment {
			out[i].kind = anySegments
		}
	}
	return out
}

// search looks for a request that the ARN of the path allow matches and none in deny does, and that
// may go to a route that is wanted. It returns the first such route, or nil.
//
// It tries every path there can be, one segment at a time. A segment is one of the fixed
// texts that come next in some path, or any other text, which are all alike. What matters of
// the segments so far is only how far into each path they lead, so there are few cases.
func search(routes []route, allow []token, deny [][]token, wanted func(route) bool) *route {
	return searchAll([][]route{routes}, allow, deny, wanted)
}

// searchAll is search for one request that may go to a wanted route in every copy of an API. It
// returns that of the first copy.
func searchAll(sets [][]route, allow []token, deny [][]token, wanted func(route) bool) *route {
	all := [][]token{pattern(allow)}
	for _, d := range deny {
		all = append(all, pattern(d))
	}
	for _, routes := range sets {
		for _, r := range routes {
			all = append(all, r.path)
		}
	}
	start := make([]places, len(all))
	for i, path := range all {
		start[i] = make(places, len(path)+1)
		start[i][0] = true
	}
	queue, seen := [][]places{start}, map[string]bool{}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		next := map[string]bool{otherText: true}
		for i, path := range all {
			for j, t := range path {
				if at[i][j] && t.kind == fixedText {
					next[t.text] = true
				}
			}
		}
		var texts []string
		for t := range next {
			texts = append(texts, t)
		}
		slices.Sort(texts)
		for _, text := range texts {
			to := make([]places, len(all))
			for i, path := range all {
				to[i] = at[i].step(path, text)
			}
			if !slices.Contains(to[0], true) {
				continue
			}
			key := fmt.Sprint(to)
			if seen[key] {
				continue
			}
			seen[key] = true
			queue = append(queue, to)
			denied := slices.ContainsFunc(to[1:1+len(deny)], places.atEnd)
			if !to[0].atEnd() || denied {
				continue
			}
			var first *route
			rest := to[1+len(deny):]
			for i, routes := range sets {
				r := goesTo(routes, rest[:len(routes)], wanted)
				if rest = rest[len(routes):]; r == nil {
					first = nil
					break
				} else if i == 0 {
					first = r
				}
			}
			if first != nil {
				return first
			}
		}
	}
	return nil
}

// places is how far into a path some segments may lead: one can be in several places, as a
// token may take one segment or more.
type places []bool

func (p places) step(path []token, text string) places {
	to := make(places, len(p))
	for i, t := range path {
		if !p[i] || t.kind == fixedText && t.text != text {
			continue
		}
		to[i+1] = true
		to[i] = to[i] || t.kind == anySegments
	}
	return to
}

func (p places) atEnd() bool { return p[len(p)-1] }

// goesTo is the first route that is wanted and that AWS may send a request to, given which
// paths it matches. AWS takes the most specific one. If that is not certain, because neither
// of two is within the other, both may get it.
func goesTo(routes []route, at []places, wanted func(route) bool) *route {
	for i, r := range routes {
		if !at[i].atEnd() || !wanted(r) {
			continue
		}
		taken := false
		for j, o := range routes {
			taken = taken || i != j && at[j].atEnd() && within(o, r)
		}
		if !taken {
			return &routes[i]
		}
	}
	return nil
}

// within says whether AWS sends a request that fits both to a, as all that fits a also fits b. Of
// one call's two routes, the one with the values that were asked for is within the other.
func within(a, b route) bool {
	if a.id == b.id {
		return a.narrowed && !b.narrowed
	}
	if a.any && !b.any {
		return false
	}
	for i, t := range b.own {
		if t.kind == anySegments {
			return len(a.own) > i
		}
		if i >= len(a.own) || a.own[i].kind == anySegments || t.kind == fixedText && a.own[i] != t {
			return false
		}
	}
	return len(a.own) == len(b.own)
}
