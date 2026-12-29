package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/url"
	"regexp"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

// maxBody is the largest body that is read, in bytes. Lambda takes no larger request.
const maxBody = 6 << 20

// Parameter is a value of the path, the query or a header.
type Parameter struct {
	Name  string
	In    string // path, query or header
	Field string // of the request's struct in Go
	// Separate is true for a list whose values each have their own name=.
	Separate bool
	Required bool
	Schema   *Schema
}

// Body is what a call takes as its body.
type Body struct {
	ContentType string // without its parameters
	Required    bool
	Schema      *Schema // nil if the method gets the bytes
}

// Input is a request that has been checked.
type Input struct {
	Caller Caller
	Method string
	Bytes  []byte // the body, if it is not JSON; nil if there is none

	values map[string]any // by the field in Go
}

// Decode fills in the request's struct. What it returns is a mistake in rdk, as every
// value has been checked, and the error's own text could have a value in it.
func (in *Input) Decode(request any) error {
	b, err := json.Marshal(in.values)
	if err == nil {
		err = json.Unmarshal(b, request)
	}
	if err != nil {
		return errors.New("rdk: a checked request does not fit its Go type")
	}
	return nil
}

// refusedError is a request that is not what the document says.
type refusedError struct {
	detail string
	fields []FieldDetail
}

func (e *refusedError) Error() string { return e.detail }

func (d *Dispatcher) read(route Route, request events.APIGatewayV2HTTPRequest) (*Input, error) {
	in := &Input{Method: request.RequestContext.HTTP.Method, values: map[string]any{}}
	query, err := queryOf(request)
	if err != nil {
		return nil, err
	}
	c := &checker{types: d.types}
	for _, p := range route.Parameters {
		c.in, c.path = p.In, []step{{name: p.Name}}
		texts, there := textsOf(p, d.types.follow(p.Schema).Type == Array, query, request)
		if !there {
			if value, ok := c.missing(p.Schema, p.Required); ok {
				in.values[p.Field] = value
			}
			continue
		}
		value, ok := c.fromText(p, texts)
		if !ok {
			continue
		}
		in.values[p.Field] = c.check(p.Schema, value)
	}
	if route.Body != nil {
		c.in, c.path = "body", nil
		if err := c.readBody(in, route.Body, request); err != nil {
			return nil, err
		}
	}
	if len(c.found) > 0 {
		return nil, &refusedError{"Some values are not what the API's document says.", c.found}
	}
	return in, nil
}

// queryOf reads the query as it was sent. API Gateway also gives it as a map, but there
// the values of a repeated name are joined with commas, which cannot be told from a comma
// in a value. The map is only for a request that a test made, without the other.
func queryOf(request events.APIGatewayV2HTTPRequest) (url.Values, error) {
	if request.RawQueryString == "" {
		out := url.Values{}
		for name, value := range request.QueryStringParameters {
			out[name] = []string{value}
		}
		return out, nil
	}
	query, err := url.ParseQuery(request.RawQueryString)
	if err != nil {
		return nil, &refusedError{detail: "The query is not valid: escape its values, as in a URL."}
	}
	return query, nil
}

// textsOf finds the values of a parameter, as text.
func textsOf(p Parameter, list bool, query url.Values, request events.APIGatewayV2HTTPRequest) ([]string, bool) {
	switch p.In {
	case "path":
		value, ok := request.PathParameters[p.Name]
		return []string{value}, ok
	case "query":
		texts, ok := query[p.Name]
		joined := request.RawQueryString == ""
		if list && ok && (joined || !p.Separate) {
			texts = strings.Split(strings.Join(texts, ","), ",")
		}
		return texts, ok
	default:
		// API Gateway makes the names small, and a test may not.
		for name, value := range request.Headers {
			if !strings.EqualFold(name, p.Name) {
				continue
			}
			if !list {
				return []string{value}, true
			}
			texts := strings.Split(value, ",")
			for i := range texts {
				texts[i] = strings.TrimSpace(texts[i])
			}
			return texts, true
		}
		return nil, false
	}
}

var integerText = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// fromText makes a value of JSON of a parameter's texts. It reports what cannot be one.
func (c *checker) fromText(p Parameter, texts []string) (any, bool) {
	schema := c.types.follow(p.Schema)
	if schema.Type != Array {
		if len(texts) != 1 {
			c.report("must be there once")
			return nil, false
		}
		return c.scalar(schema, texts[0])
	}
	out := make([]any, len(texts))
	item := c.types.follow(schema.Items)
	for i, text := range texts {
		c.push(step{index: i})
		value, ok := c.scalar(item, text)
		c.pop()
		if !ok {
			return nil, false
		}
		out[i] = value
	}
	return out, true
}

func (c *checker) scalar(schema *Schema, text string) (any, bool) {
	switch schema.Type {
	case Boolean:
		if text == "true" || text == "false" {
			return text == "true", true
		}
	case Integer:
		if integerText.MatchString(text) {
			return json.Number(text), true
		}
	case Number:
		// What JSON takes for a number, and not NaN, 0x1 or 1_000.
		if text != "" && strings.Trim(text, "0123456789+-.eE") == "" && json.Valid([]byte(text)) {
			return json.Number(text), true
		}
	default:
		if validText(text) {
			return text, true
		}
		c.report("must be text in UTF-8")
		return nil, false
	}
	c.report(mustBe(schema.Type))
	return nil, false
}

func (c *checker) readBody(in *Input, body *Body, request events.APIGatewayV2HTTPRequest) error {
	if len(request.Body) > base64.StdEncoding.EncodedLen(maxBody) {
		return &refusedError{detail: "The body is too large."}
	}
	raw := []byte(request.Body)
	if request.IsBase64Encoded {
		var err error
		if raw, err = base64.StdEncoding.DecodeString(request.Body); err != nil {
			return &refusedError{detail: "The body cannot be read."}
		}
	}
	if len(raw) > maxBody {
		return &refusedError{detail: "The body is too large."}
	}
	if len(raw) == 0 {
		if body.Required {
			return &refusedError{detail: "The body is missing."}
		}
		return nil
	}
	var sent string
	for name, value := range request.Headers {
		if strings.EqualFold(name, "content-type") {
			sent = value
		}
	}
	kind, params, err := mime.ParseMediaType(sent)
	if charset := params["charset"]; err != nil || kind != body.ContentType || charset != "" && !strings.EqualFold(charset, "utf-8") {
		return &refusedError{detail: "The header Content-Type must be " + body.ContentType + "."}
	}
	if body.Schema == nil {
		in.Bytes = raw
		return nil
	}
	value, why := parseJSON(raw)
	if why != "" {
		return &refusedError{detail: "The body " + why + "."}
	}
	in.values["Body"] = c.check(body.Schema, value)
	return nil
}
