// Package apidiff says what differs between two copies of one API's OpenAPI document, and if
// that is in a call that somebody makes. rdk checks a pull request with it. It also writes the
// package into the project, whose tests check a deployed API with it, so that the two cannot
// differ. That is why it uses only Go's own library.
//
// The documents are somebody else's. Whatever the text takes from them is quoted and short.
package apidiff

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Result is what differs. It is empty, but for the versions, for two copies that say the same.
type Result struct {
	// Changed has a sentence for each named call that has changed, or that is not in the second
	// copy: its method, path, security, parameters, body or answers.
	Changed []string
	// Others has the rest: other calls, and what only people read.
	Others []string
	// Before and After are the info.version of each, quoted. They are only for people: an API can
	// change and keep its version.
	Before, After string
}

// Compare compares two documents in JSON. Named are the operationIds of the calls that somebody
// makes, which the first copy has.
func Compare(before, after []byte, named []string) (Result, error) {
	a, err := read(before)
	if err != nil {
		return Result{}, fmt.Errorf("the first copy: %w", err)
	}
	b, err := read(after)
	if err != nil {
		return Result{}, err
	}
	out := Result{Before: a.version(), After: b.version()}
	c := &comparison{a: a, b: b, same: map[pair][2]map[string]any{}}

	named = slices.Compact(slices.Sorted(slices.Values(named)))
	var notes []string
	for _, id := range named {
		was := a.byID(id)
		if was == nil {
			return Result{}, fmt.Errorf("the first copy has no call %s", quote(id))
		}
		now := b.byID(id)
		if now == nil {
			text := "the call " + quote(id) + " is not there any more"
			if other := b.byRoute(was); other != nil {
				text += ": " + other.route() + " is now " + other.name()
			}
			out.Changed = append(out.Changed, text)
			continue
		}
		c.steps = maxSteps
		if found := c.operation(was, now); len(found) > 0 {
			out.Changed = append(out.Changed, "the call "+quote(id)+" has changed: "+strings.Join(found, "; "))
		} else if !equal(was.op, now.op) {
			notes = append(notes, was.name())
		}
	}

	var added, gone, changed []string
	c.steps = maxSteps
	for _, was := range a.operations {
		if was.id != "" && slices.Contains(named, was.id) {
			continue
		}
		now := b.find(was)
		switch {
		case now == nil:
			gone = append(gone, was.name())
		case len(c.operation(was, now)) > 0:
			changed = append(changed, was.name())
		case !equal(was.op, now.op):
			notes = append(notes, was.name())
		}
	}
	for _, now := range b.operations {
		if a.find(now) == nil {
			added = append(added, now.name())
		}
	}
	for _, group := range []struct {
		says  string
		names []string
	}{{"new calls: ", added}, {"calls that are not there any more: ", gone}, {"other calls that have changed: ", changed}, {"what only people read has changed in: ", notes}} {
		if len(group.names) > 0 {
			out.Others = append(out.Others, group.says+list(group.names))
		}
	}
	if len(out.Changed)+len(out.Others) == 0 && !equal(a.root, b.root) {
		out.Others = append(out.Others, "a part of the document that is in no call by itself has changed")
	}
	return out, nil
}

// methods are the fields of a path that are calls.
var methods = []string{"delete", "get", "head", "options", "patch", "post", "put", "trace"}

type document struct {
	root       map[string]any
	operations []*operation // by path, then by method
}

type operation struct {
	id, method, path string
	item, op         map[string]any
}

func (o *operation) route() string { return o.method + " " + short(o.path) }

func (o *operation) name() string {
	if o.id == "" {
		return o.route()
	}
	return quote(o.id)
}

func read(raw []byte) (*document, error) {
	var root map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&root); err != nil {
		return nil, errors.New("it is not a JSON document")
	}
	if version, ok := root["openapi"].(string); !ok || !strings.HasPrefix(version, "3.") {
		return nil, errors.New("it is not an OpenAPI 3 document")
	}
	out := &document{root: root}
	paths, _ := root["paths"].(map[string]any)
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		item, _ := out.resolve(paths[path])
		if item == nil || !strings.HasPrefix(path, "/") {
			continue
		}
		for _, method := range methods {
			if op, ok := item[method].(map[string]any); ok {
				id, _ := op["operationId"].(string)
				out.operations = append(out.operations, &operation{id, strings.ToUpper(method), path, item, op})
			}
		}
	}
	return out, nil
}

func (d *document) version() string {
	info, _ := d.root["info"].(map[string]any)
	version, _ := info["version"].(string)
	return quote(version)
}

func (d *document) byID(id string) *operation {
	for _, o := range d.operations {
		if o.id == id {
			return o
		}
	}
	return nil
}

func (d *document) byRoute(like *operation) *operation {
	for _, o := range d.operations {
		if o.method == like.method && o.path == like.path {
			return o
		}
	}
	return nil
}

// find is the same call as another copy's.
func (d *document) find(like *operation) *operation {
	if like.id != "" {
		return d.byID(like.id)
	}
	if o := d.byRoute(like); o != nil && o.id == "" {
		return o
	}
	return nil
}

var unescape = strings.NewReplacer("~1", "/", "~0", "~")

// resolve follows a value's $ref, and any that it leads to. It is nil if that is no mapping.
// Beside are the fields that are beside a $ref.
func (d *document) resolve(v any) (value map[string]any, beside []map[string]any) {
	m, _ := v.(map[string]any)
	for range 100 {
		ref, ok := m["$ref"].(string)
		if !ok {
			return m, beside
		}
		if len(m) > 1 {
			beside = append(beside, m)
		}
		rest, ok := strings.CutPrefix(ref, "#/")
		if !ok {
			return nil, beside
		}
		var at any = d.root
		for _, token := range strings.Split(rest, "/") {
			token = unescape.Replace(decodePercent(token))
			switch in := at.(type) {
			case map[string]any:
				at = in[token]
			case []any:
				i, err := strconv.Atoi(token)
				if err != nil || i < 0 || i >= len(in) {
					return nil, beside
				}
				at = in[i]
			default:
				return nil, beside
			}
		}
		m, _ = at.(map[string]any)
	}
	return nil, beside // it leads back to itself
}

func decodePercent(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if b, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				out.WriteByte(byte(b))
				i += 2
				continue
			}
		}
		out.WriteByte(s[i])
	}
	return out.String()
}

// kind says what the keys of a mapping are.
type kind int

const (
	fields kind = iota // of OpenAPI's
	names              // that the author chose
	data               // values of the API's: nothing in them is OpenAPI's
)

// nameMaps are the fields whose keys are names.
var nameMaps = map[string]bool{
	"properties": true, "patternProperties": true, "$defs": true, "dependentSchemas": true, "headers": true,
	"content": true, "encoding": true, "mapping": true, "dependentRequired": true,
}

var dataFields = map[string]bool{"default": true, "enum": true, "const": true}

// notes are the fields that change nothing for who makes a call.
var notes = map[string]bool{
	"title": true, "summary": true, "description": true, "example": true, "examples": true,
	"deprecated": true, "externalDocs": true, "$comment": true, "links": true,
}

// offFields mean the same if they are false as if they are not there.
var offFields = map[string]bool{
	"required": true, "nullable": true, "readOnly": true, "writeOnly": true, "uniqueItems": true,
	"allowReserved": true, "allowEmptyValue": true, "exclusiveMinimum": true, "exclusiveMaximum": true,
}

// anyOrder are the lists whose order means nothing.
var anyOrder = map[string]bool{"required": true, "enum": true, "type": true}

func counts(key string, v any) bool {
	return !notes[key] && !strings.HasPrefix(strings.ToLower(key), "x-") && !(offFields[key] && v == false)
}

// maxSteps keeps two hostile documents from being compared for ever.
const maxSteps = 2_000_000

// pair is two mappings that are compared, by their addresses.
type pair struct {
	a, b uintptr
	kind kind
}

type comparison struct {
	a, b *document
	// same are the pairs that were found to be the same, and trying those that are being
	// compared. A schema can contain itself, so a pair that is met again says nothing new. They
	// hold the mappings, as the address of one that is gone could be another's.
	same, trying map[pair][2]map[string]any
	steps        int
}

// operation is what differs between two calls, in the parts that count.
func (c *comparison) operation(a, b *operation) []string {
	var out []string
	if a.method != b.method || a.path != b.path {
		out = append(out, "it was "+a.route()+" and is "+b.route())
	}
	if !slices.Equal(c.a.security(a), c.b.security(b)) {
		out = append(out, "its security")
	}
	part := func(says string, find func() string) {
		c.trying = map[pair][2]map[string]any{}
		if at := find(); at != "" {
			out = append(out, says+at)
			return
		}
		maps.Copy(c.same, c.trying)
	}
	part("its parameters", func() string {
		return c.mapping(c.a.parameters(a), c.b.parameters(b), names)
	})
	part("its request body", func() string { return c.optional(a.op["requestBody"], b.op["requestBody"], fields) })
	part("its answers", func() string { return c.optional(a.op["responses"], b.op["responses"], names) })
	return out
}

// parameters are those of a call, by where each is and its name. A path's are for each of its
// calls, unless a call has its own of the same name.
func (d *document) parameters(o *operation) map[string]any {
	out := map[string]any{}
	for _, owner := range []map[string]any{o.item, o.op} {
		list, _ := owner["parameters"].([]any)
		for _, v := range list {
			p, _ := d.resolve(v)
			in, _ := p["in"].(string)
			name, _ := p["name"].(string)
			if in == "header" {
				name = strings.ToLower(name)
			}
			p = maps.Clone(p)
			delete(p, "name") // which is in the key, without its capitals
			out[in+" "+name] = p
		}
	}
	return out
}

// security is the ways to be let in, each with what its schemes are, and not what the document
// calls them. It is empty for a call that is open.
func (d *document) security(o *operation) []string {
	security, ok := o.op["security"]
	if !ok {
		security = d.root["security"]
	}
	components, _ := d.root["components"].(map[string]any)
	schemes, _ := components["securitySchemes"].(map[string]any)
	list, _ := security.([]any)
	var out []string
	for _, v := range list {
		way, _ := v.(map[string]any)
		all := []string{}
		for name, scopes := range way {
			scheme, _ := d.resolve(schemes[name])
			means := map[string]any{"scopes": sorted(scopes), "name": name}
			if scheme != nil {
				delete(means, "name")
			}
			for key, value := range scheme {
				if !counts(key, value) || key == "bearerFormat" {
					continue
				}
				if text, ok := value.(string); ok && key == "scheme" {
					value = strings.ToLower(text)
				}
				means["scheme "+key] = value
			}
			all = append(all, text(means))
		}
		slices.Sort(all)
		out = append(out, strings.Join(all, " and "))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

const isGone, isNew = " (gone)", " (new)"

// optional compares two values of which either may not be there. It returns the place of the
// first difference and what it is, or "".
func (c *comparison) optional(a, b any, k kind) string {
	switch {
	case a == nil && b == nil:
		return ""
	case a == nil:
		return isNew
	case b == nil:
		return isGone
	}
	return c.value(a, b, k)
}

const isOther = " (changed)"

func (c *comparison) value(a, b any, k kind) string {
	if c.steps--; c.steps < 0 {
		return " (too large to compare)"
	}
	if k == data {
		if !equal(a, b) {
			return isOther
		}
		return ""
	}
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok != bok {
		return isOther
	}
	if aok {
		if k == names {
			return c.mapping(am, bm, k)
		}
		return c.fields(am, bm)
	}
	al, aok := a.([]any)
	bl, bok := b.([]any)
	if aok != bok || len(al) != len(bl) {
		return isOther
	}
	if !aok {
		if !equal(a, b) {
			return isOther
		}
		return ""
	}
	for i := range al {
		if at := c.value(al[i], bl[i], fields); at != "" {
			return "[" + strconv.Itoa(i) + "]" + at
		}
	}
	return ""
}

// fields compares two objects of OpenAPI's, either of which can be a $ref.
func (c *comparison) fields(a, b map[string]any) string {
	at, besideA := c.a.resolve(a)
	bt, besideB := c.b.resolve(b)
	if (at == nil) != (bt == nil) {
		return isOther
	}
	if at == nil {
		if !equal(a, b) {
			return isOther
		}
		return ""
	}
	if len(besideA)+len(besideB) > 0 {
		if at := c.mapping(together(besideA), together(besideB), fields); at != "" {
			return at
		}
	}
	return c.mapping(at, bt, fields)
}

// together is what is beside a $ref, and beside those that it leads to.
func together(all []map[string]any) map[string]any {
	out := map[string]any{}
	for _, m := range slices.Backward(all) {
		maps.Copy(out, m)
	}
	delete(out, "$ref")
	return out
}

func (c *comparison) mapping(a, b map[string]any, k kind) string {
	p := pair{reflect.ValueOf(a).Pointer(), reflect.ValueOf(b).Pointer(), k}
	if _, known := c.same[p]; known {
		return ""
	}
	if _, known := c.trying[p]; known {
		return ""
	}
	c.trying[p] = [2]map[string]any{a, b}
	keys := slices.Collect(maps.Keys(a))
	keys = slices.AppendSeq(keys, maps.Keys(b))
	slices.Sort(keys)
	for _, key := range slices.Compact(keys) {
		av, aok := a[key]
		bv, bok := b[key]
		inner := fields
		if k == fields {
			aok, bok = aok && counts(key, av), bok && counts(key, bv)
			switch {
			case anyOrder[key]:
				av, bv, inner = sorted(av), sorted(bv), data
			case dataFields[key]:
				inner = data
			case nameMaps[key]:
				inner = names
			}
		}
		at := ""
		switch {
		case aok && bok:
			at = c.value(av, bv, inner)
		case aok:
			at = isGone
		case bok:
			at = isNew
		}
		if at != "" {
			return ", " + quote(key) + at
		}
	}
	return ""
}

// sorted is a list without its order. One item is the same as a list of it, as in type.
func sorted(v any) any {
	l, ok := v.([]any)
	if !ok {
		l = []any{v}
	}
	out := make([]string, len(l))
	for i, item := range l {
		out[i] = text(item)
	}
	slices.Sort(out)
	return strings.Join(slices.Compact(out), " ")
}

// equal reports whether two values are the same, whatever way their numbers are written.
func equal(a, b any) bool { return reflect.DeepEqual(a, b) || text(a) == text(b) }

func text(v any) string {
	b, err := json.Marshal(plain(v))
	if err != nil {
		return "" // unreachable: it came from JSON
	}
	return string(b)
}

// plain writes each number in one way: 1.0 and 10e-1 as 1.
func plain(v any) any {
	switch v := v.(type) {
	case json.Number:
		return json.Number(number(string(v)))
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = plain(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = plain(item)
		}
		return out
	}
	return v
}

// number is the same text for the same number, with all of its digits, which a float64 does not
// keep: a whole number, and a power of ten if there is one.
func number(s string) string {
	mantissa, power, _ := strings.Cut(strings.ToLower(s), "e")
	exponent := 0
	if power != "" {
		var err error
		if exponent, err = strconv.Atoi(power); err != nil {
			return s // more than anybody can mean
		}
	}
	mantissa, minus := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0"
	}
	exponent -= len(fraction)
	trimmed := strings.TrimRight(digits, "0")
	exponent += len(digits) - len(trimmed)
	if minus {
		trimmed = "-" + trimmed
	}
	if exponent == 0 {
		return trimmed
	}
	return trimmed + "e" + strconv.Itoa(exponent)
}

const maxText = 80

// short is text of the document's that is not too long, on one line, and only in signs that
// can be seen.
func short(s string) string {
	q := quote(s)
	return q[1 : len(q)-1]
}

// quote is the same in quotes, which the text cannot end, as any quote in it is escaped.
func quote(s string) string {
	q := strconv.QuoteToASCII(s)
	if len(q)-2 > maxText {
		q = strings.TrimRight(q[:1+maxText], `\`) + `..."`
	}
	return q
}

const maxNames = 10

func list(all []string) string {
	if len(all) > maxNames {
		return strings.Join(all[:maxNames], ", ") + fmt.Sprintf(" and %d more", len(all)-maxNames)
	}
	return strings.Join(all, ", ")
}
