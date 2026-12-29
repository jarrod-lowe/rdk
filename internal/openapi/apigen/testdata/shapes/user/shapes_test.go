// Package shapes sends random values that fit the document through the generated code, and
// compares what comes out: whatever passes the check has to fit the type in Go, and to
// come out of it as it went in.
package shapes

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"

	api "example.com/m/rdk-managed/api/shapes"
)

type Handler struct{}

func (Handler) Echo(_ context.Context, request api.EchoRequest) (api.EchoReply, error) {
	return api.Echo200{Body: request.Body}, nil
}

type object = map[string]any

func read(text string) any {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		panic(err.Error() + ": " + text)
	}
	return v
}

type maker struct {
	*rand.Rand
	defs object
	used map[string]int
}

func (m *maker) deref(s object) object {
	for s["$ref"] != nil && s["type"] == nil {
		s = m.defs[strings.TrimPrefix(s["$ref"].(string), "#/$defs/")].(object)
	}
	return s
}

// make is a value that fits s, and what has to come out for it.
func (m *maker) make(s object, depth int) (in, out any) {
	if of, ok := s["anyOf"].([]any); ok {
		if m.IntN(3) == 0 {
			return nil, nil
		}
		return m.make(of[0].(object), depth)
	}
	s = m.deref(s)
	kind, _ := s["type"].(string)
	if both, ok := s["type"].([]any); ok {
		if kind = both[0].(string); m.IntN(3) == 0 {
			return nil, nil
		}
	}
	if values, ok := s["enum"].([]any); ok {
		v := values[m.IntN(len(values))]
		return v, v
	}
	pick := func(texts ...string) (any, any) {
		v := read(texts[m.IntN(len(texts))])
		return v, v
	}
	switch kind {
	case "string":
		switch s["format"] {
		case "date":
			return pick(`"2026-02-28"`, `"0001-01-01"`)
		case "date-time":
			return pick(`"2026-01-02T03:04:05Z"`, `"2026-01-02T03:04:05.123456789+13:45"`, `"2026-01-02T03:04:05.5Z"`, `"9999-12-31T23:59:59-23:59"`, `"0000-01-01T00:00:00Z"`)
		case "uuid":
			return pick(`"123e4567-e89b-12d3-a456-426614174000"`, `"123E4567-E89B-12D3-A456-426614174000"`)
		case "email":
			return pick(`"a@example.com"`, `"\"a b\"@example.com"`)
		}
		if s["contentEncoding"] != nil {
			return pick(`""`, `"aGk="`, `"//79"`)
		}
		return pick(`"a"`, `"\u2028<&>\u0000é"`, `"null"`, `"1"`, `"😀"`)
	case "integer":
		if s["multipleOf"] != nil {
			return read("4.0"), read("4")
		}
		values := []string{"0", "1", "2147483647", "1.0", "1e2", "1000E-3", "-0"}
		if s["$ref"] == "#/$defs/int64" {
			values = append(values, "9007199254740993", "9223372036854775807", "9.223372036854775807e18")
		}
		in, _ := pick(values...)
		whole, _ := new(big.Rat).SetString(in.(json.Number).String())
		return in, json.Number(whole.Num().String())
	case "number":
		// Also for the format float: a float32 would make 0.1 more than a maximum of 0.1, and
		// 1e-100 a zero that exclusiveMinimum refuses.
		if s["exclusiveMinimum"] != nil {
			return pick("0.1", "1e-100", "5e-324")
		}
		return pick("0", "0.1", "-1e300", "1e-100", "123456789.125", "5e-324", "1e2")
	case "boolean":
		return pick("true", "false")
	case "array":
		ins, outs := []any{}, []any{}
		for range m.IntN(3) {
			in, out := m.make(s["items"].(object), depth+1)
			if s["uniqueItems"] == nil || !slices.ContainsFunc(ins, func(v any) bool { return reflect.DeepEqual(v, in) }) {
				ins, outs = append(ins, in), append(outs, out)
			}
		}
		return ins, outs
	case "object":
		in, out := object{}, object{}
		properties, _ := s["properties"].(object)
		if more, ok := s["additionalProperties"].(object); ok {
			for _, name := range []string{"", "a", "A", "é", "a b"}[m.IntN(6)%5:] {
				in[name], out[name] = m.make(more, depth+1)
			}
			return in, out
		}
		required, _ := s["required"].([]any)
		for name, p := range properties {
			p := p.(object)
			if slices.Contains(required, any(name)) || m.IntN(2) == 0 && depth < 5 {
				m.used[name]++
				in[name], out[name] = m.make(p, depth+1)
			} else if d, there := p["default"]; there {
				out[name] = d
				if n, ok := d.(json.Number); ok {
					whole, _ := new(big.Rat).SetString(n.String())
					out[name] = json.Number(whole.RatString())
				}
			}
			// The same name in other capitals must not get in its way.
			if other := strings.ToUpper(name); s["additionalProperties"] == nil && properties[other] == nil && m.IntN(4) == 0 {
				in[other] = "unknown"
			}
		}
		return in, out
	}
	return pick("null", `{"b":[1,null,{"a":1e400}],"a":12345678901234567890}`, "1.50", `"a"`)
}

// same is reflect.DeepEqual, but for two ways to write one number or one time.
func same(a, b any) bool {
	switch a := a.(type) {
	case json.Number:
		b, ok := b.(json.Number)
		x, _ := new(big.Rat).SetString(a.String())
		y, _ := new(big.Rat).SetString(b.String())
		return ok && x.Cmp(y) == 0
	case string:
		b, ok := b.(string)
		x, err := time.Parse(time.RFC3339, a)
		y, _ := time.Parse(time.RFC3339, b)
		return ok && (a == b || err == nil && x.Equal(y))
	case []any:
		b, ok := b.([]any)
		return ok && slices.EqualFunc(a, b, same)
	case object:
		b, ok := b.(object)
		if !ok || len(a) != len(b) {
			return false
		}
		for name, v := range a {
			if w, there := b[name]; !there || !same(v, w) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

func TestWhatPassesFitsItsTypeAndComesOutTheSame(t *testing.T) {
	d, err := api.New(&Handler{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../rdk-managed/api/shapes/schemas.json")
	if err != nil {
		t.Fatal(err)
	}
	m := &maker{rand.New(rand.NewPCG(1, 2)), read(string(raw)).(object)["$defs"].(object), map[string]int{}}
	var r events.APIGatewayV2HTTPRequest
	r.RouteKey = "POST /shapes"
	r.RequestContext.AccountID = "111122223333"
	r.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		IAM: &events.APIGatewayV2HTTPRequestContextAuthorizerIAMDescription{UserARN: "arn:aws:sts::111122223333:assumed-role/reader/session"},
	}
	r.Headers = map[string]string{"content-type": "application/json"}
	wrong := 0
	for range 20000 {
		in, want := m.make(object{"$ref": "#/$defs/schema.Shape"}, 0)
		b, _ := json.Marshal(in)
		if strings.Contains(string(b), "1e400") {
			continue // refused before the check, as no float64 can hold it
		}
		r.Body = string(b)
		out, _ := d.Handle(context.Background(), r)
		// No header of the reply is set, so none may be there.
		if out.StatusCode == 200 && len(out.Headers) == 1 && same(want, read(out.Body)) {
			continue
		}
		if wrong++; wrong <= 5 {
			w, _ := json.Marshal(want)
			t.Errorf("status %d, headers %v\nin   %s\nwant %s\ngot  %s", out.StatusCode, out.Headers, b, w, out.Body)
		}
	}
	if wrong > 0 {
		t.Error(fmt.Sprint(wrong, " values did not come out as they went in"))
	}
	for name, p := range m.defs["schema.Shape"].(object)["properties"].(object) {
		if m.used[name] == 0 {
			t.Errorf("%s was never there: %v", name, p)
		}
	}
}
