package main

import (
	"path/filepath"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// The golden project names the same schemas in two APIs' documents, in two versions of OpenAPI, and for a queue. One type
// goes the whole way: from a request, through the function that answers it, to the function of the queue.
func TestSchemasInAPIsEndToEnd(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	copyDefinitions(t, filepath.Join("testdata", "golden", "api-schemas"), work)
	writeFiles(t, work, map[string]string{"go.mod": "module example.com/golden\n\ngo 1.26\n"})
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	defs, _, err := parse.Dir(store, apply.DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	get := []string{"get"}
	for _, r := range generate.GoRequires(defs) {
		get = append(get, r.Path+"@"+r.Version)
	}
	mustGo(t, work, nil, get...)
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...") // with the handlers as rdk seeds them
	writeFiles(t, work, map[string]string{"use/use_test.go": usesSchemasInAPIs})
	mustGo(t, work, nil, "vet", "./...")
	mustGo(t, work, nil, "test", "-race", "./...")
}

const usesSchemasInAPIs = `package use

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"

	desk "example.com/golden/rdk-managed/api/clerk"
	kiosk "example.com/golden/rdk-managed/api/machine"
	"example.com/golden/rdk-managed/httpapi"
	"example.com/golden/rdk-managed/queue"
	"example.com/golden/rdk-managed/queues/packer"
	"example.com/golden/rdk-managed/schemas"
)

// seen is what the functions got. Each has the same type.
type seen struct{ parcels []schemas.Parcel }

type problems struct{}

func (problems) Problem(_ context.Context, p httpapi.Problem) httpapi.ProblemReply {
	return httpapi.ProblemReply{}
}

type clerk struct {
	problems
	*seen
}

func (c clerk) AddParcel(_ context.Context, r desk.AddParcelRequest) (desk.AddParcelReply, error) {
	c.parcels = append(c.parcels, r.Body)
	return desk.AddParcel201{Body: desk.Receipt{Id: "a1", Parcel: r.Body, PickedUpAt: &r.Body.To}}, nil
}

func (c clerk) SetHome(_ context.Context, r desk.SetHomeRequest) (desk.SetHomeReply, error) {
	return desk.SetHome200{Body: r.Body}, nil
}

type machine struct {
	problems
	*seen
}

func (m machine) DropParcel(_ context.Context, r kiosk.DropParcelRequest) (kiosk.DropParcelReply, error) {
	m.parcels = append(m.parcels, r.Body)
	return kiosk.DropParcel200{Body: r.Body}, nil
}

type packer struct{ *seen }

func (p packer) Parcels(_ context.Context, m queue.Message[schemas.Parcel]) error {
	p.parcels = append(p.parcels, m.Body)
	return nil
}

func request(route, body string) events.APIGatewayV2HTTPRequest {
	r := events.APIGatewayV2HTTPRequest{RouteKey: route, Body: body, Headers: map[string]string{"content-type": "application/json"}}
	r.RequestContext.AccountID = "111122223333"
	r.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		IAM: &events.APIGatewayV2HTTPRequestContextAuthorizerIAMDescription{UserARN: "arn:aws:sts::111122223333:assumed-role/reader/session"}}
	return r
}

const (
	given  = ` + "`" + `{"type":"parcel","to":{"country":"NZ","city":"Nelson"},"weight":2.5,"note":null,"returnTo":null,"with":[{"type":"parcel","to":{"country":"AU"},"weight":1}]}` + "`" + `
	filled = ` + "`" + `{"type":"parcel","to":{"country":"NZ","city":"Nelson"},"weight":2.5,"speed":"slow","note":null,"returnTo":null,"with":[{"type":"parcel","to":{"country":"AU"},"weight":1,"speed":"slow"}]}` + "`" + `
)

// same says whether two texts in JSON have one value.
func same(t *testing.T, a, b string) bool {
	t.Helper()
	var x, y any
	if err := errors.Join(json.Unmarshal([]byte(a), &x), json.Unmarshal([]byte(b), &y)); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}

func TestOneTypeInTwoAPIsAndAQueue(t *testing.T) {
	s := &seen{}
	one, err := desk.New(clerk{seen: s})
	if err != nil {
		t.Fatal(err)
	}
	two, err := kiosk.New(machine{seen: s})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		d     *httpapi.Dispatcher
		route string
		body  string
		code  int
		want  string
	}{
		{"3.1", one, "POST /parcels", given, 201, ` + "`" + `{"id":"a1","parcel":` + "` + filled + `" + `,"pickedUpAt":{"country":"NZ","city":"Nelson"}}` + "`" + `},
		{"3.0", two, "POST /parcels", given, 200, filled},
		{"another name for it", one, "PUT /home", ` + "`" + `{"country":"NZ"}` + "`" + `, 200, ` + "`" + `{"country":"NZ"}` + "`" + `},
		{"another fixed value", one, "POST /parcels", strings.Replace(given, "parcel", "letter", 1), 400, ""},
		{"another fixed value in 3.0", two, "POST /parcels", strings.Replace(given, "parcel", "letter", 1), 400, ""},
		{"no fixed value", two, "POST /parcels", strings.Replace(given, ` + "`" + `"type":"parcel",` + "`" + `, "", 1), 400, ""},
		{"a wrong country, a file further", one, "POST /parcels", strings.Replace(given, "AU", "au", 1), 400, ""},
		{"a wrong country in 3.0", two, "POST /parcels", strings.Replace(given, "AU", "au", 1), 400, ""},
		{"nothing is no weight", two, "POST /parcels", strings.Replace(given, "2.5", "0", 1), 400, ""},
		{"nothing is no weight in 3.1", one, "POST /parcels", strings.Replace(given, "2.5", "0", 1), 400, ""},
		{"a field too many", one, "PUT /home", ` + "`" + `{"country":"NZ","street":"x"}` + "`" + `, 400, ""},
	} {
		out, err := tt.d.Handle(t.Context(), request(tt.route, tt.body))
		if err != nil || out.StatusCode != tt.code || tt.want != "" && !same(t, out.Body, tt.want) {
			t.Errorf("%s: %d, %v\ngot  %s\nwant %s", tt.name, out.StatusCode, err, out.Body, tt.want)
		}
	}
	if len(s.parcels) != 2 || *s.parcels[0].Speed != schemas.ParcelSpeedSlow || s.parcels[0].With[0].Speed == nil {
		t.Fatalf("the functions got %+v", s.parcels)
	}

	// What the API got goes to the queue as it is.
	t.Setenv("RDK_CALLERS", ` + "`" + `{"parcels": {"name": "demo-dev-parcels", "waits_seconds": []}}` + "`" + `)
	body, err := json.Marshal(s.parcels[0])
	if err != nil || string(body) != filled {
		t.Errorf("%s, %v", body, err)
	}
	q, err := queues.New(packer{s})
	if err != nil {
		t.Fatal(err)
	}
	out, err := q.Handle(t.Context(), events.SQSEvent{Records: []events.SQSMessage{{MessageId: "m", Body: string(body), EventSourceARN: "arn:aws:sqs:ap-southeast-2:123456789012:demo-dev-parcels"}}})
	if err != nil || len(out.BatchItemFailures) != 0 || len(s.parcels) != 3 || s.parcels[2].To != s.parcels[0].To && *s.parcels[2].To.City != "Nelson" {
		t.Errorf("%+v, %v, %+v", out, err, s.parcels)
	}
}

// New fills in what is fixed, for a reply as for a message.
func TestAReplyOfTheFunctionsOwn(t *testing.T) {
	made, err := schemas.NewParcel(schemas.Parcel{To: schemas.Address{Country: "NZ"}, Weight: 1})
	if err != nil || made.Type != schemas.ParcelTypeParcel {
		t.Errorf("%+v, %v", made, err)
	}
	var _ kiosk.DropParcelReply = kiosk.DropParcel200{Body: made}
}

func TestThePublishedDocumentIsWhole(t *testing.T) {
	d, err := desk.New(clerk{seen: &seen{}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := d.Handle(t.Context(), events.APIGatewayV2HTTPRequest{RouteKey: "GET /openapi.json"})
	if err != nil || out.StatusCode != 200 {
		t.Fatalf("%d, %v", out.StatusCode, err)
	}
	file, err := os.ReadFile("../rdk-managed/openapi/desk.json")
	if err != nil {
		t.Fatal(err)
	}
	if out.Body != string(file) || strings.Contains(out.Body, ".yaml") || strings.Contains(out.Body, "$schema") || !strings.Contains(out.Body, ` + "`" + `"#/components/schemas/Parcel"` + "`" + `) {
		t.Errorf("it is not the document as a whole:\n%s", out.Body)
	}
}
`
