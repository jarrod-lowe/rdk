package openapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// PublishedPath is where every API of rdk's answers the document that it publishes, to anyone
// (DD-48). No document can have a call of its own there: see RuleReserved.
const PublishedPath = "/openapi.json"

// CanaryStage is the name of the stage that every API of rdk's has beside its normal one, for new code (DD-86). On
// AWS's own address a path whose first part is this goes to that stage, so no call can have one: see RuleCanary.
const CanaryStage = "canary"

// Methods are those that a call with AnyMethod takes: every one that an HTTP API has.
var Methods = []string{"DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"}

// methodID is the operationId of a call with any method, where it is written out for one of
// them: other becomes otherGet.
func methodID(id, method string) string { return id + method[:1] + strings.ToLower(method[1:]) }

// checkMethodIDs refuses a call with any method whose operationId, written out for each method,
// is the same as another call's in Go. Every other operationId has been read.
func (r *reader) checkMethodIDs() {
	for _, entry := range r.pathItems() {
		item := r.resolve(entry)
		id := item.get(anyMethodKey).get("operationId")
		if !id.is(stringNode) {
			continue
		}
		name := GoName(id.text)
		if name == "" || r.ids[strings.ToLower(name)] != id {
			continue // reported
		}
		for _, method := range Methods {
			if item.get(strings.ToLower(method)) != nil {
				continue
			}
			key := strings.ToLower(methodID(name, method))
			if other := r.ids[key]; other != nil {
				r.reportOnce(id, RuleName, fmt.Sprintf("the operationId %q is of a call with any method, which the document that the API publishes has once for each, and %q would be the same name as one that comes from line %d",
					id.text, methodID(id.text, method), other.line), "change one of the two operationIds")
				continue
			}
			r.ids[key] = id
		}
	}
}

// publish makes the document that the API publishes: standard OpenAPI, with nothing in it of how
// the API is made. It is the same bytes for the same document (DD-1). What rdk could not read
// again, nobody else should have to, so that is a problem of the document's.
func (r *reader) publish() []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(r.public(r.root, objectFields)); err != nil { // the keys of a map are sorted
		r.report(r.root, RuleStructure, "the document that the API publishes cannot be written: "+err.Error(), "")
		return nil
	}
	if b.Len() > maxBytes {
		r.report(r.root, RuleUnsupported, fmt.Sprintf("the document that the API publishes would be larger than %d MiB", maxBytes>>20), "split the API into several documents; a call with any method is there seven times")
		return nil
	}
	again, err := readJSON(b.Bytes())
	if err != nil {
		r.report(r.root, RuleStructure, "the document that the API publishes cannot be read: "+err.Error(), "")
		return nil
	}
	check := newReader(r.file, again, true)
	check.read()
	for _, p := range check.found {
		at, _ := r.root.at(p.at.tokens())
		r.reportOnce(at, p.Rule, "the document that the API publishes has no x- keys, and without them "+p.Field+" is wrong: "+p.Summary, p.Hint)
	}
	return b.Bytes()
}

// public is what the published document has for n, whose keys are of the kind.
func (r *reader) public(n *node, kind fieldKind) any {
	if n.is(listNode) {
		out := make([]any, len(n.items))
		for i, item := range n.items {
			out[i] = r.public(item, objectFields)
		}
		return out
	}
	if !n.is(mapNode) {
		return n.value()
	}
	if r.isScheme(n) {
		if out := publicScheme(n); out != nil {
			return out
		}
	}
	if kind == linkFields {
		r.checkLink(n)
	}
	out := map[string]any{}
	for _, item := range n.items {
		switch p := r.partOf(n, item, kind); {
		case p.extension:
			// Beside a $ref it is not read, so it is not published either.
			if item.key == anyMethodKey && r.isPathItem(n) && n.get("$ref") == nil {
				maps.Copy(out, r.eachMethod(n, item))
			}
		case item.key == "security" && kind == objectFields:
			out[item.key] = r.publicSecurity(item)
		case item.key == "securitySchemes" && n == r.root.get("components"):
			if schemes, _ := r.public(item, p.kind).(map[string]any); len(schemes) > 0 {
				out[item.key] = schemes
			}
		case kind == nameFields && n == r.root.get("components").get("securitySchemes") && r.schemeIsOpen(item):
			// The calls say that they are open, and this only told rdk so.
		case p.data:
			out[item.key] = item.value()
		default:
			out[item.key] = r.public(item, p.kind)
		}
	}
	if !r.v31 && !r.published && r.isOperation(n) {
		if auth := r.auth(n); auth.Check == AuthToken && auth.Scope != "" {
			out["description"] = strings.TrimSpace(n.textOf("description") + "\n\nThe login token needs the scope " + auth.Scope + ".")
		}
	}
	return out
}

// isOperation reports whether n is a call, in a path of the document's own.
func (r *reader) isOperation(n *node) bool {
	return r.isPathItem(n.parent) && (n.key == anyMethodKey || slices.Contains(Methods, strings.ToUpper(n.key)))
}

// withoutScopes is a list of security for a document of OpenAPI 3.0, which allows a scope only for
// OAuth and OpenID Connect. Both need addresses that rdk does not know before a deployment, so the
// scheme for a login token is plain HTTP, and the scope is in the call's description. In 3.1 any
// scheme can have one.
func (r *reader) withoutScopes(security *node) any {
	ways, ok := security.value().([]any)
	if !ok {
		return security.value()
	}
	for _, way := range ways {
		uses, _ := way.(map[string]any)
		for name := range uses {
			if r.resolve(r.root.get("components").get("securitySchemes").get(name)).textOf(authKey) != "" {
				uses[name] = []any{}
			}
		}
	}
	return ways
}

// checkLink refuses a link to a call that takes any method. The published document has that call
// once for each method, and which one is meant is not for rdk to guess.
func (r *reader) checkLink(link *node) {
	target := ""
	if ref := link.textOf("operationRef"); strings.HasPrefix(ref, "#") && strings.Contains(ref, anyMethodKey) {
		target = ref
	}
	for _, entry := range r.pathItems() {
		if id := r.resolve(entry).get(anyMethodKey).textOf("operationId"); id != "" && id == link.textOf("operationId") {
			target = id
		}
	}
	if target != "" {
		r.reportOnce(link, RuleReference, fmt.Sprintf("the link is to %q, a call with any method, which the document that the API publishes has once for each method", target),
			"give the path a call for the method that the link is for, and link to that")
	}
}

// publicScheme is a security scheme in the form that says by itself what a call asks for, or nil
// for one that rdk does not check.
func publicScheme(n *node) map[string]any {
	out := map[string]any{"type": "http"}
	keep := []string{"description"}
	switch AuthCheck(n.textOf(authKey)) {
	case AuthIAM:
		out["scheme"] = schemeIAM
	case AuthToken:
		out["scheme"], keep = schemeToken, append(keep, "bearerFormat")
	default:
		return nil
	}
	for _, key := range keep {
		if v := n.get(key); v != nil {
			out[key] = v.value()
		}
	}
	return out
}

// eachMethod is the operation of a path that takes any method, once for each that has none of
// its own there.
func (r *reader) eachMethod(item, op *node) map[string]any {
	out := map[string]any{}
	for _, method := range Methods {
		key := strings.ToLower(method)
		one, ok := r.public(op, objectFields).(map[string]any)
		if !ok || item.get(key) != nil {
			continue
		}
		if id := op.textOf("operationId"); id != "" {
			one["operationId"] = methodID(id, method)
		}
		if method == "GET" || method == "HEAD" {
			delete(one, "requestBody") // which means nothing there: see requestBody
		}
		out[key] = one
	}
	return out
}

// The schemes of HTTP that a published document has for the two checks.
const (
	schemeIAM   = "aws4-hmac-sha256"
	schemeToken = "bearer"
)

// publishedAuth is what a published document says of op's caller, in OpenAPI's own words. It has
// no Check for anything but the two that rdk knows, and then says why: what to do about those is
// for whoever reads the document. A token's Pool is not known.
func (r *reader) publishedAuth(op *node) Auth {
	security := op.get("security")
	if security == nil {
		security = r.root.get("security")
	}
	if security == nil || security.is(listNode) && len(security.items) == 0 {
		return Auth{Unknown: UnknownOpen}
	}
	if !security.is(listNode) {
		return Auth{Unknown: UnknownScheme}
	}
	way := security.items[0]
	switch {
	case len(security.items) > 1 || len(way.keys()) > 1:
		return Auth{Unknown: UnknownSeveral}
	case way.is(mapNode) && len(way.items) == 0:
		return Auth{Unknown: UnknownOpen}
	case !way.is(mapNode):
		return Auth{Unknown: UnknownScheme}
	}
	use := way.items[0]
	scheme := r.resolve(r.root.get("components").get("securitySchemes").get(use.key))
	if scheme.textOf("type") == "http" && use.is(listNode) {
		switch strings.ToLower(scheme.textOf("scheme")) {
		case schemeIAM:
			if len(use.items) == 0 {
				return Auth{Check: AuthIAM}
			}
		case schemeToken:
			auth := Auth{Check: AuthToken}
			if len(use.items) == 1 && use.items[0].is(stringNode) {
				auth.Scope, auth.ScopeAt = use.items[0].text, place(use.items[0])
			}
			return auth
		}
	}
	return Auth{Unknown: UnknownScheme}
}

// tokens is the place of n, as at follows it.
func (n *node) tokens() []string {
	var out []string
	for ; n != nil && n.parent != nil; n = n.parent {
		t := n.key
		if n.parent.kind == listNode {
			t = fmt.Sprint(n.index)
		}
		out = append(out, t)
	}
	slices.Reverse(out)
	return out
}
