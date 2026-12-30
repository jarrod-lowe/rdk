package openapi

import (
	"fmt"
	"slices"
	"strings"
)

// This file is what an API needs of its document if web pages elsewhere may call it (CORS,
// DD-57). Before most calls a browser sends a check of its own, an OPTIONS request without a
// login. AWS answers that itself, but only if no route takes it.

// PageMethods are the methods that c has a route for in such an API: its own, or for a call with
// AnyMethod each one but OPTIONS that no other call has at the same path.
func (d *Document) PageMethods(c Call) []string {
	if c.Method != AnyMethod {
		return []string{c.Method}
	}
	var out []string
	for _, method := range Methods {
		if method != "OPTIONS" && !slices.ContainsFunc(d.Calls, func(o Call) bool { return o.Path == c.Path && o.Method == method }) {
			out = append(out, method)
		}
	}
	return out
}

// PageAccess is what a browser is told that a page may send and read. Each list is sorted and has
// nothing twice, and none has a *.
type PageAccess struct {
	Methods        []string
	RequestHeaders []string // in small letters, as are the next
	ReplyHeaders   []string
}

// PageAccess is what the calls use. GET is always there, for PublishedPath, and so are the
// headers of a login and of a body's type, which no document has as parameters.
func (d *Document) PageAccess() PageAccess {
	out := PageAccess{Methods: []string{"GET"}, RequestHeaders: []string{"authorization", "content-type"}}
	for _, c := range d.Calls {
		out.Methods = append(out.Methods, d.PageMethods(c)...)
		request, reply := c.headers()
		for _, h := range request {
			out.RequestHeaders = append(out.RequestHeaders, strings.ToLower(h.Name))
		}
		for _, h := range reply {
			out.ReplyHeaders = append(out.ReplyHeaders, strings.ToLower(h.Name))
		}
	}
	for _, list := range []*[]string{&out.Methods, &out.RequestHeaders, &out.ReplyHeaders} {
		slices.Sort(*list)
		*list = slices.Compact(*list)
	}
	return out
}

// headers are those that the call takes and answers with. A CatchAll call has only their names.
func (c Call) headers() (request, reply []HeaderName) {
	request, reply = slices.Clone(c.RequestHeaders), slices.Clone(c.ReplyHeaders)
	for _, p := range c.Parameters {
		if p.In == InHeader {
			request = append(request, HeaderName{p.Name, p.At})
		}
	}
	for _, r := range c.Replies {
		for _, h := range r.Headers {
			reply = append(reply, HeaderName{h.Name, h.At})
		}
	}
	return request, reply
}

// CheckForPages is what is wrong with the document of an API that web pages elsewhere may call.
func (d *Document) CheckForPages() Problems {
	var out Problems
	add := func(at Place, rule Rule, summary, hint string) {
		out = append(out, Problem{Rule: rule, File: d.File, Line: at.Line, Field: at.Field, Summary: summary, Hint: hint})
	}
	routes := 0
	var several *Call // the first that is more than one route
	for i, c := range d.Calls {
		methods := d.PageMethods(c)
		routes += len(methods)
		if len(methods) > 1 && several == nil {
			several = &d.Calls[i]
		}
		if c.Method == "OPTIONS" {
			add(c.At, RuleOperation, "the call would get the check that a browser makes before a call from another website, which AWS answers itself for an API with cors_origins", "remove the operation, or cors_origins from the API's definition")
		}
		if len(methods) == 0 {
			add(c.At, RuleOperation, "the call would get only OPTIONS, as other calls have every other method of its path, and AWS answers that itself for an API with cors_origins", "remove the operation, or one of the others")
		}
		request, reply := c.headers()
		for _, h := range append(request, reply...) {
			if !headerName.MatchString(h.Name) || strings.Contains(h.Name, "*") {
				add(h.At, RuleUnsupported, fmt.Sprintf("%q cannot be the name of a header in an API with cors_origins, which tells browsers each name", h.Name), "correct the name; a * would mean every header")
			}
		}
	}
	if routes > maxCalls && several != nil { // more calls than that are refused without cors_origins too
		add(several.At, RuleOperation, fmt.Sprintf("the document's calls are %d routes, and rdk makes at most %d, as an HTTP API of AWS has 300 with the one for %s: in an API with cors_origins, a call with any method, such as this, is a route for each", routes, maxCalls, PublishedPath),
			"write only the methods that are needed, or split the API into several documents")
	}
	return out.Sorted()
}

// headerNames are the headers that a CatchAll call says it takes and answers with. Nothing else of
// those parts is read, as its code gets the request as it came.
func (r *reader) headerNames(item, op *node) (request, reply []HeaderName) {
	for _, owner := range []*node{item, op} {
		if list := owner.get("parameters"); list.is(listNode) {
			for _, n := range list.items {
				if p := r.resolve(n); p.textOf("in") == string(InHeader) {
					request = append(request, HeaderName{p.textOf("name"), place(p)})
				}
			}
		}
	}
	if responses := op.get("responses"); responses.is(mapNode) {
		for _, n := range responses.items {
			if headers := r.resolve(n).get("headers"); !strings.HasPrefix(n.key, "x-") && headers.is(mapNode) {
				for _, h := range headers.items {
					reply = append(reply, HeaderName{h.key, place(h)})
				}
			}
		}
	}
	return request, reply
}
