package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Type is what a value is.
type Type string

const (
	Any     Type = "any"
	String  Type = "string"
	Integer Type = "integer"
	Number  Type = "number"
	Boolean Type = "boolean"
	Array   Type = "array"
	Object  Type = "object"
	Map     Type = "map" // an object whose names the caller chooses
)

// Schema is what a value has to fit. rdk makes these from the API's document.
type Schema struct {
	Ref      string // the name of a schema in Types; only Nullable counts beside it
	Type     Type
	Nullable bool

	Format               string
	Enum                 []string // the values allowed, as text
	MinLength, MaxLength *int
	Pattern              *regexp.Regexp

	Min, Max             *int64
	Multiple             int64
	MinNumber, MaxNumber *Bound

	Items              *Schema // of an array or a map
	MinItems, MaxItems *int    // of an array, or the fields of an object or a map
	Unique             bool

	Properties []Property
	Closed     bool

	Default string // in JSON; "" if there is none
}

// Bound is a limit of a number.
type Bound struct {
	Value     float64
	Exclusive bool
}

// Property is a field of an object.
type Property struct {
	Name     string
	Required bool
	Schema   *Schema
}

// Types are the schemas that others refer to, by name.
type Types map[string]*Schema

// Ptr is a pointer to a limit.
func Ptr[T any](value T) *T { return &value }

func (t Types) follow(s *Schema) *Schema {
	for s.Ref != "" {
		s = t[s.Ref]
	}
	return s
}

// Check checks a value, in JSON, against a schema, and says what is wrong with it. rdk
// uses it on the defaults that a document has.
func (t Types) Check(s *Schema, raw []byte) []string {
	value, why := parseJSON(raw)
	if why != "" {
		return []string{why}
	}
	c := &checker{types: t}
	c.check(s, value)
	var out []string
	for _, f := range c.found {
		out = append(out, strings.TrimSpace(f.Name+" "+f.Detail))
	}
	return out
}

// reply checks a body that a method returned. It returns the body, and what is wrong with
// it. A nil slice or map in Go is null in JSON, which is easy to forget, so where the
// document has a list or an object that cannot be null, this makes it an empty one.
func (t Types) reply(s *Schema, raw []byte) ([]byte, []FieldDetail, error) {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	var value any
	if err := d.Decode(&value); err != nil {
		return nil, nil, errors.New("rdk: the reply cannot be read again")
	}
	c := &checker{types: t, in: "body", isReply: true}
	value = c.check(s, value)
	if !c.filled {
		return raw, c.found, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, nil, errors.New("rdk: the reply cannot be written again")
	}
	return raw, c.found, nil
}

// maxFound is how many mistakes are reported of one request.
const maxFound = 20

// step is one part of the place of a value.
type step struct {
	name  string // from the document, or "" for index
	index int
}

// checker checks one request or reply. It never keeps or reports a value, or a name that
// is not in the document: those are the caller's, and can be private.
type checker struct {
	types   Types
	in      string
	path    []step
	found   []FieldDetail
	isReply bool
	filled  bool // a nil list or map of a reply was made an empty one
}

func (c *checker) push(s step) { c.path = append(c.path, s) }
func (c *checker) pop()        { c.path = c.path[:len(c.path)-1] }

func (c *checker) report(detail string) {
	if len(c.found) >= maxFound {
		return
	}
	var name strings.Builder
	for i, s := range c.path {
		if i > 0 || c.in == "body" || c.in == "" {
			name.WriteByte('/')
		}
		if s.name != "" {
			name.WriteString(s.name)
		} else {
			name.WriteString(strconv.Itoa(s.index))
		}
	}
	c.found = append(c.found, FieldDetail{In: c.in, Name: name.String(), Detail: detail})
}

func mustBe(t Type) string {
	switch t {
	case Integer:
		return "must be an integer"
	case Array:
		return "must be an array"
	case Object, Map:
		return "must be an object"
	default:
		return "must be a " + string(t)
	}
}

// missing is the value of something that is not there, if it has one.
func (c *checker) missing(s *Schema, required bool) (any, bool) {
	if required {
		c.report("is missing")
		return nil, false
	}
	if s = c.types.withDefault(s); s.Default == "" || c.isReply {
		return nil, false
	}
	// rdk checked it when it made the code. Check also writes 1.0 as Go reads an integer.
	value, _ := parseJSON([]byte(s.Default))
	return c.check(s, value), true
}

// withDefault is the first schema that has a default, from s to what it stands for.
func (t Types) withDefault(s *Schema) *Schema {
	for s.Default == "" && s.Ref != "" {
		s = t[s.Ref]
	}
	return s
}

// check checks a value, and returns it as the Go type can take it: without the fields
// that the document does not have, and with the defaults of those that are missing.
// encoding/json takes a name in other capitals for the same field, so one that is not in
// the document must not reach it.
func (c *checker) check(s *Schema, value any) any {
	nullable := s.Nullable
	for s.Ref != "" {
		s = c.types[s.Ref]
		nullable = nullable || s.Nullable
	}
	if s.Type == Any {
		return value
	}
	if value == nil {
		if nullable {
			return nil
		}
		if c.isReply && s.Type == Array {
			value, c.filled = []any{}, true
		} else if c.isReply && s.Type == Map {
			value, c.filled = map[string]any{}, true
		}
	}
	switch s.Type {
	case String:
		if text, ok := value.(string); ok {
			c.checkString(s, text)
			return text
		}
	case Boolean:
		if b, ok := value.(bool); ok {
			c.checkEnum(s, strconv.FormatBool(b))
			return b
		}
	case Integer:
		if n, ok := value.(json.Number); ok {
			return c.checkInteger(s, n)
		}
	case Number:
		if n, ok := value.(json.Number); ok {
			c.checkNumber(s, n)
			return n
		}
	case Array:
		if list, ok := value.([]any); ok {
			return c.checkArray(s, list)
		}
	case Object, Map:
		if object, ok := value.(map[string]any); ok {
			return c.checkObject(s, object)
		}
	}
	c.report(mustBe(s.Type))
	return nil
}

func (c *checker) checkEnum(s *Schema, text string) {
	if len(s.Enum) == 0 || slices.Contains(s.Enum, text) {
		return
	}
	if len(s.Enum) > 10 {
		c.report("must be one of the values in the API's document")
		return
	}
	c.report("must be one of: " + strings.Join(s.Enum, ", "))
}

func (c *checker) checkString(s *Schema, text string) {
	c.checkEnum(s, text)
	if n := utf8.RuneCountInString(text); s.MinLength != nil && n < *s.MinLength {
		c.report("must have at least " + plural(*s.MinLength, "character"))
	} else if s.MaxLength != nil && n > *s.MaxLength {
		c.report("must have at most " + plural(*s.MaxLength, "character"))
	}
	if s.Pattern != nil && !s.Pattern.MatchString(text) {
		c.report("must match the pattern " + s.Pattern.String())
	}
	if s.Format != "" && !hasFormat(s.Format, text) {
		c.report("must be a valid " + s.Format)
	}
}

func plural(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

func hasFormat(format, text string) bool {
	switch format {
	case "date-time":
		var t time.Time // which is also what reads it later
		return t.UnmarshalText([]byte(text)) == nil
	case "date":
		_, err := time.Parse(time.DateOnly, text)
		return err == nil
	case "uuid":
		return uuid.MatchString(text)
	case "email":
		a, err := mail.ParseAddress(text)
		return err == nil && a.Address == text
	case "uri":
		u, err := url.Parse(text)
		return err == nil && u.IsAbs()
	case "ipv4", "ipv6":
		a, err := netip.ParseAddr(text)
		return err == nil && a.Is4() == (format == "ipv4") && a.Zone() == ""
	case "byte":
		_, err := base64.StdEncoding.DecodeString(text)
		return err == nil
	case "password":
		return true
	}
	return false // rdk refuses a document with any other
}

// maxExact is the largest number that a float64 holds with every integer below it.
const maxExact = 1 << 53

// wholeNumber is the integer that a number is, also one such as 1.0 or 1e3.
func wholeNumber(n json.Number) (int64, bool) {
	if i, err := strconv.ParseInt(n.String(), 10, 64); err == nil {
		return i, true
	}
	f, err := strconv.ParseFloat(n.String(), 64)
	if err != nil || f != math.Trunc(f) || math.Abs(f) > maxExact || !strings.ContainsAny(n.String(), ".eE") {
		return 0, false
	}
	return int64(f), true
}

func (c *checker) checkInteger(s *Schema, n json.Number) any {
	i, ok := wholeNumber(n)
	switch {
	case !ok:
		c.report("must be an integer that is not too large")
		return nil
	case s.Format == "int32" && (i < math.MinInt32 || i > math.MaxInt32):
		c.report("must be an integer of 32 bits")
	case s.Min != nil && i < *s.Min:
		c.report(fmt.Sprintf("must be at least %d", *s.Min))
	case s.Max != nil && i > *s.Max:
		c.report(fmt.Sprintf("must be at most %d", *s.Max))
	case s.Multiple != 0 && i%s.Multiple != 0:
		c.report(fmt.Sprintf("must be a multiple of %d", s.Multiple))
	}
	c.checkEnum(s, strconv.FormatInt(i, 10))
	return json.Number(strconv.FormatInt(i, 10))
}

func (c *checker) checkNumber(s *Schema, n json.Number) {
	f, err := strconv.ParseFloat(n.String(), 64)
	if err != nil || s.Format == "float" && math.Abs(f) > math.MaxFloat32 {
		c.report("must be a number that is not too large")
		return
	}
	if b := s.MinNumber; b != nil && (f < b.Value || b.Exclusive && f == b.Value) {
		c.report("must be " + limit(b, "at least", "more than"))
	}
	if b := s.MaxNumber; b != nil && (f > b.Value || b.Exclusive && f == b.Value) {
		c.report("must be " + limit(b, "at most", "less than"))
	}
}

func limit(b *Bound, with, without string) string {
	if b.Exclusive {
		with = without
	}
	return with + " " + strconv.FormatFloat(b.Value, 'g', -1, 64)
}

func (c *checker) checkCount(s *Schema, n int, thing string) {
	if s.MinItems != nil && n < *s.MinItems {
		c.report("must have at least " + plural(*s.MinItems, thing))
	}
	if s.MaxItems != nil && n > *s.MaxItems {
		c.report("must have at most " + plural(*s.MaxItems, thing))
	}
}

func (c *checker) checkArray(s *Schema, list []any) any {
	c.checkCount(s, len(list), "item")
	if s.Unique {
		seen := map[string]bool{}
		for _, item := range list {
			text := canonical(item)
			if seen[text] {
				c.report("must not have the same item twice")
				break
			}
			seen[text] = true
		}
	}
	out := make([]any, len(list))
	for i, item := range list {
		c.push(step{index: i})
		out[i] = c.check(s.Items, item)
		c.pop()
	}
	return out
}

// canonical is a value as text that is the same for equal values, such as 1 and 1.0.
func canonical(value any) string {
	b, err := json.Marshal(simplify(value))
	if err != nil {
		return "" // unreachable: the value was read from JSON
	}
	return string(b)
}

func simplify(value any) any {
	switch value := value.(type) {
	case json.Number:
		if i, ok := wholeNumber(value); ok {
			return i
		}
		if f, err := strconv.ParseFloat(value.String(), 64); err == nil && strings.ContainsAny(value.String(), ".eE") {
			return f
		}
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = simplify(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(value))
		for name, item := range value {
			out[name] = simplify(item)
		}
		return out
	}
	return value
}

func (c *checker) checkObject(s *Schema, object map[string]any) any {
	c.checkCount(s, len(object), "field")
	out := make(map[string]any, len(object))
	if s.Type == Map {
		// In the order of the names, so that the same body has the same answer.
		names := make([]string, 0, len(object))
		for name := range object {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			c.push(step{name: "*"}) // the name is the caller's
			out[name] = c.check(s.Items, object[name])
			c.pop()
		}
		return out
	}
	known := 0
	for _, p := range s.Properties {
		value, there := object[p.Name]
		c.push(step{name: escape.Replace(p.Name)})
		if there {
			known++
			out[p.Name] = c.check(p.Schema, value)
		} else if value, ok := c.missing(p.Schema, p.Required); ok {
			out[p.Name] = value
		}
		c.pop()
	}
	if s.Closed && known < len(object) {
		c.report("has a field that is not in the API's document")
	}
	return out
}

// escape is that of a JSON Pointer.
var escape = strings.NewReplacer("~", "~0", "/", "~1")
