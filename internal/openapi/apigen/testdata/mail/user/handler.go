// Package mail is what a user would write behind the made-up mail API. The end-to-end
// test puts it into a new module, together with what rdk generates.
package mail

import (
	"context"
	"encoding/base64"
	"errors"

	"github.com/aws/aws-lambda-go/events"

	api "example.com/m/rdk-managed/api/mail"
	"example.com/m/rdk-managed/httpapi"
)

// Handler keeps the last request, so that the test can look at it.
type Handler struct{ last any }

func (h *Handler) ListThreads(_ context.Context, request api.ListThreadsRequest) (api.ListThreadsReply, error) {
	h.last = request
	if request.Label == "none" {
		text := "no such label"
		return api.ListThreadsDefault{Status: 404, Body: api.Problem{Code: 7, Text: &text}}, nil
	}
	next, state := "n1", api.StateOpen
	threads := []api.Thread{{
		Id: "t1", From: api.Address{Email: "a@example.com", Name: httpapi.Null[string]()}, State: &state,
		Replies: []api.Thread{}, Parent: &api.Thread{Id: "t0", From: api.Address{Email: "b@example.com"}},
	}}
	return api.ListThreads200{XTotal: 1, XNext: &next, Body: api.ListThreads200Body{Threads: threads}}, nil
}

func (h *Handler) ModifyThreads(_ context.Context, request api.ModifyThreadsRequest) (api.ModifyThreadsReply, error) {
	h.last = request
	switch request.Body.Ids[0] {
	case "conflict":
		return api.ModifyThreads409{}, nil
	case "wrong-range":
		return api.ModifyThreads4XX{Status: 500}, nil
	case "another-reply":
		return api.ModifyThreads4XX{Status: 409}, nil
	case "error":
		return nil, errors.New("the table secret-table is gone")
	case "panic":
		panic("secret-panic")
	case "nothing":
		return nil, nil
	case "nil-pointer":
		return (*api.ModifyThreads409)(nil), nil
	}
	return api.ModifyThreads200{Body: api.ModifyThreads200Body{Changed: int32(len(request.Body.Ids))}}, nil
}

func (h *Handler) GetMessage(_ context.Context, request api.GetMessageRequest) (api.GetMessageReply, error) {
	h.last = request
	return api.GetMessage200{Body: []byte("From: \xff")}, nil
}

func (h *Handler) Echo(_ context.Context, request api.EchoRequest) (api.EchoReply, error) {
	h.last = request
	return api.Echo200{Body: request.Body}, nil
}

func (h *Handler) Files(_ context.Context, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	caller, err := httpapi.CallerOf(request)
	return events.APIGatewayV2HTTPResponse{
		StatusCode: 200, IsBase64Encoded: true,
		Body: base64.StdEncoding.EncodeToString([]byte(caller.Role + " " + request.PathParameters["path"])),
	}, err
}
