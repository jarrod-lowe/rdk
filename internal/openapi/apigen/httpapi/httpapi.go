// Package httpapi is the managed half of a function behind an AWS HTTP API. For each
// request it finds the call, checks who makes it and every value against the API's
// document, and gives the user's method typed values. It answers for the method if
// something is wrong. rdk copies this package, byte for byte, into rdk-managed/ on every
// apply, so edits made there are lost; it is also a real package in rdk's own module so
// that it is compiled and unit tested here.
//
// Two rules hold everywhere in it. Nothing that a caller sent is ever in an answer or in
// the log: what is wrong is said with the names that the document has. And what this
// package does not understand is refused, never let through.
package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

// ErrNotImplemented is what a method returns that is not written yet. The caller gets the
// status 501.
var ErrNotImplemented = errors.New("not implemented")

// Problem is why this package answers a request itself. None of it comes from the
// request, so all of it can be sent to the caller.
type Problem struct {
	Status int           // 400, 403, 404, 500 or 501
	Title  string        // of the status, such as Bad Request
	Detail string        // what is wrong, for a person; "" for a 500
	Fields []FieldDetail // of a 400: what is wrong with each value
}

// FieldDetail is what is wrong with one value of a request.
type FieldDetail struct {
	In     string `json:"in"`     // path, query, header or body
	Name   string `json:"name"`   // of the parameter, or the place in the body, such as /labels/0
	Detail string `json:"detail"` // such as: must be a string
}

// ProblemReply is a Problem in the project's own format.
type ProblemReply struct {
	ContentType string // application/problem+json if empty
	Body        any    // becomes JSON
}

// Problems puts a Problem in the project's own format.
type Problems interface {
	Problem(ctx context.Context, p Problem) ProblemReply
}

// Route is one call of the API.
type Route struct {
	// Name is the call's operationId, for the log.
	Name string
	Auth Auth

	// Raw answers a call that takes the rest of the path. If it is set, only Name and
	// Auth count beside it, and nothing but the caller is checked.
	Raw func(context.Context, events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error)

	Parameters []Parameter
	Body       *Body // nil if the call takes none
	Call       func(context.Context, *Input) (Reply, error)
}

// Dispatcher answers the requests of one function.
type Dispatcher struct {
	routes   map[string]Route // by the routeKey of API Gateway, such as GET /labels/{id}
	types    Types
	problems Problems
}

// New makes a Dispatcher. The generated code calls it.
func New(problems Problems, types Types, routes map[string]Route) *Dispatcher {
	return &Dispatcher{routes, types, problems}
}

// Handle answers one request. The error is always nil, as Lambda would show its text to
// the caller as a bare 500: every failure is logged, and becomes an answer.
func (d *Dispatcher) Handle(ctx context.Context, request events.APIGatewayV2HTTPRequest) (response events.APIGatewayV2HTTPResponse, _ error) {
	route, ok := d.routes[request.RouteKey]
	if !ok {
		slog.WarnContext(ctx, "the API's document has no such call", "route_key", request.RouteKey)
		return d.problem(ctx, Problem{Status: http.StatusNotFound, Detail: "There is no such call."}), nil
	}
	// A panic must not end the process, or show the caller anything.
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, "the call panicked", "call", route.Name, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			response = d.problem(ctx, Problem{Status: http.StatusInternalServerError})
		}
	}()

	caller, err := callerOf(route.Auth, request)
	if err != nil {
		slog.WarnContext(ctx, "the caller was refused", "call", route.Name, "reason", err.Error())
		return d.problem(ctx, Problem{Status: http.StatusForbidden, Detail: "The caller is not allowed to make this call."}), nil
	}
	if route.Raw != nil {
		response, err = route.Raw(ctx, request)
	} else {
		response, err = d.call(ctx, route, caller, request)
	}
	var refused *refusedError
	switch {
	case err == nil:
		return response, nil
	case errors.As(err, &refused):
		slog.WarnContext(ctx, "the request was refused", "call", route.Name, "detail", refused.detail, "fields", refused.fields)
		return d.problem(ctx, Problem{Status: http.StatusBadRequest, Detail: refused.detail, Fields: refused.fields}), nil
	case errors.Is(err, ErrNotImplemented):
		slog.ErrorContext(ctx, "the call is not implemented", "call", route.Name)
		return d.problem(ctx, Problem{Status: http.StatusNotImplemented, Detail: "This call is not implemented yet."}), nil
	default:
		slog.ErrorContext(ctx, "the call returned an error", "call", route.Name, "error", fmt.Sprint(err))
		return d.problem(ctx, Problem{Status: http.StatusInternalServerError}), nil
	}
}

func (d *Dispatcher) call(ctx context.Context, route Route, caller Caller, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	in, err := d.read(route, request)
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	in.Caller = caller
	reply, err := route.Call(ctx, in)
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	return d.response(ctx, route, reply)
}

// problem is the answer to a request that no method answered. The project's own code
// makes its body, and if that fails too, the caller still gets the status.
func (d *Dispatcher) problem(ctx context.Context, p Problem) (response events.APIGatewayV2HTTPResponse) {
	p.Title = http.StatusText(p.Status)
	plain := func() events.APIGatewayV2HTTPResponse {
		return events.APIGatewayV2HTTPResponse{
			StatusCode: p.Status,
			Headers:    map[string]string{"content-type": "application/problem+json"},
			Body:       fmt.Sprintf(`{"status":%d,"title":%q}`, p.Status, p.Title),
		}
	}
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "the Problem method panicked", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			response = plain()
		}
	}()
	reply := d.problems.Problem(ctx, p)
	body, err := json.Marshal(reply.Body)
	if err != nil {
		slog.ErrorContext(ctx, "what the Problem method returned cannot be JSON", "error", err.Error())
		return plain()
	}
	response = plain()
	response.Body = string(body)
	if reply.ContentType != "" {
		response.Headers["content-type"] = reply.ContentType
	}
	return response
}

// Reply is a method's answer, as the generated code hands it over.
type Reply struct {
	Status  int
	Range   int // the first digit that Status has to have, if the document leaves the rest open; 0 for any
	Headers []Header
	// ContentType is "" if there is no body. The body is Bytes if Schema is nil.
	ContentType string
	Body        any
	Bytes       []byte
	Schema      *Schema
}

// Header is a header of a Reply. A nil pointer in Value is a header that is not there.
type Header struct {
	Name   string
	Value  any
	Schema *Schema
}

func (d *Dispatcher) response(ctx context.Context, route Route, reply Reply) (events.APIGatewayV2HTTPResponse, error) {
	out := events.APIGatewayV2HTTPResponse{StatusCode: reply.Status, Headers: map[string]string{}}
	if reply.Status < 200 || reply.Status > 599 || reply.Range != 0 && reply.Status/100 != reply.Range {
		return out, fmt.Errorf("the reply has the status %d, which the API's document does not allow there", reply.Status)
	}
	for _, h := range reply.Headers {
		value, there, err := headerText(h.Value)
		if err != nil {
			return out, fmt.Errorf("the reply's header %s: %w", h.Name, err)
		}
		if there {
			out.Headers[strings.ToLower(h.Name)] = value
		}
	}
	if reply.ContentType == "" {
		return out, nil
	}
	out.Headers["content-type"] = reply.ContentType
	if reply.Schema == nil {
		out.Body, out.IsBase64Encoded = base64.StdEncoding.EncodeToString(reply.Bytes), true
		return out, nil
	}
	body, err := json.Marshal(reply.Body)
	if err != nil {
		return out, fmt.Errorf("the reply cannot be JSON: %w", err)
	}
	body, wrong, err := d.types.reply(reply.Schema, body)
	if err != nil {
		return out, err
	}
	if len(wrong) > 0 {
		// It is sent all the same: a value that was stored before a rule was added to the
		// document would otherwise make the call fail for good.
		slog.ErrorContext(ctx, "the reply is not what the API's document says", "call", route.Name, "status", reply.Status, "fields", wrong)
	}
	out.Body = string(body)
	return out, nil
}

// headerText is a value as a header has it.
func headerText(value any) (text string, there bool, err error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", false, errors.New("it cannot be text")
	}
	if string(b) == "null" {
		return "", false, nil
	}
	if b[0] == '"' {
		if err := json.Unmarshal(b, &text); err != nil {
			return "", false, errors.New("it cannot be text")
		}
	} else {
		text = string(b)
	}
	// A line break would let what is in the value become a header of its own.
	if strings.ContainsFunc(text, func(c rune) bool { return c < ' ' && c != '\t' || c == 0x7f }) {
		return "", false, errors.New("it has a line break or another control character")
	}
	return text, true, nil
}
