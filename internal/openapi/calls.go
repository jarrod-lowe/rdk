package openapi

import (
	"cmp"
	"fmt"
	"mime"
	"regexp"
	"slices"
	"strings"
)

// definitionName is rdk's rule for the names of resources, as in package parse.
var definitionName = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)

// pathItems are the paths of the document, each as its entry in paths, whatever it is.
func (r *reader) pathItems() []*node {
	var out []*node
	if paths := r.root.get("paths"); paths.is(mapNode) {
		for _, item := range paths.items {
			if strings.HasPrefix(item.key, "/") {
				out = append(out, item)
			}
		}
	}
	return out
}

func (r *reader) calls() []Call {
	var calls []Call
	shapes := map[string]*node{}
	checks := map[string]AuthCheck{} // of the first call of each function; "" once one differs
	r.checkTop()
	for _, entry := range r.pathItems() {
		path := r.path(entry)
		if path != nil {
			if other := shapes[shape(path)]; other != nil {
				r.report(entry, RulePath, fmt.Sprintf("AWS takes this for the same path as %s: only the names of the variables differ", other.key), "put the operations of both in one path")
			}
			shapes[shape(path)] = entry
		}
		if first, _, _ := strings.Cut(strings.TrimPrefix(entry.key, "/"), "/"); first == CanaryStage && !r.published {
			r.report(entry, RuleCanary, "AWS's own address of every API keeps the paths that begin with /"+CanaryStage+" for new code that the pipeline tests, so no call would get to this one there",
				"give the path another first part, such as /v1/"+CanaryStage)
		}
		item := r.resolve(entry)
		if !item.is(mapNode) {
			if item != nil {
				r.reportShape(item, "a path has to be a mapping of its operations")
			}
			continue
		}
		if trace := item.get("trace"); trace != nil {
			r.report(trace, RuleOperation, "an HTTP API of AWS has no TRACE method", "remove the operation")
		}
		before := len(calls)
		for _, op := range item.items {
			if methods[op.key] == "" {
				continue
			}
			if !op.is(mapNode) {
				r.reportShape(op, "an operation has to be a mapping")
				continue
			}
			if entry.key == PublishedPath && !r.published && (op.key == "get" || op.key == anyMethodKey) {
				r.report(op, RuleReserved, "every API answers GET "+PublishedPath+" itself, with the document that it publishes", "give this call another path, or only other methods")
			}
			c := r.call(entry, item, op, path)
			if len(calls) == 0 {
				r.first = c.Function
			}
			calls = append(calls, c)
			if c.Function == "" || c.Auth.Check == "" {
				continue // reported
			}
			first, known := checks[c.Function]
			if !known {
				checks[c.Function] = c.Auth.Check
			} else if first != "" && first != c.Auth.Check {
				checks[c.Function] = ""
				was, is := "a call with the check "+string(first), "this call has the check "+string(c.Auth.Check)
				if first == AuthOpen {
					was = "a call that anyone may make"
				}
				if c.Auth.Check == AuthOpen {
					is = "anyone may make this call"
				}
				r.reportOnce(op, RuleCallers, fmt.Sprintf("the function %q answers %s already, and %s: a function has one kind of caller", c.Function, was, is),
					"name another function for one of the two, with "+functionKey+"; they can share Go packages")
			}
		}
		if len(calls) == before {
			r.report(entry, RuleOperation, "the path has no operation", "add one, such as get, or remove the path")
		}
	}
	if !r.published {
		r.checkMethodIDs()
	}
	if len(calls) == 0 && len(r.found) == 0 {
		r.report(r.root, RuleOperation, "the document has no calls", "add a path with an operation to paths")
	}
	if len(calls) > maxCalls && !r.published {
		r.report(r.root.get("paths"), RuleOperation, fmt.Sprintf("the document has %d calls, and rdk makes at most %d, as an HTTP API of AWS has 300 with the one for %s", len(calls), maxCalls, PublishedPath), "split the API into several documents, or let one call with {name+} take several")
	}
	slices.SortFunc(calls, func(a, b Call) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Method, b.Method))
	})
	return calls
}

func (r *reader) call(entry, item, op *node, path []segment) Call {
	c := Call{
		Method: methods[op.key], Path: entry.key, Function: r.function(item, op), Auth: r.auth(op), Data: r.data(op),
		Description: cmp.Or(op.textOf("description"), op.textOf("summary")), At: place(op),
	}
	c.OperationID, c.GoName = r.operationID(op)
	c.CatchAll = len(path) > 0 && path[len(path)-1].catchAll
	if c.Auth.Check == AuthOpen {
		r.checkOpenCall(op, c)
	}
	if c.CatchAll {
		c.RequestHeaders, c.ReplyHeaders = r.headerNames(item, op)
		return c
	}
	c.Parameters = r.parameters(item, op, path)
	c.Body = r.requestBody(op)
	c.Replies = r.replies(op)
	return c
}

// function is the function that answers op: what the operation says, else the path, else
// the document.
func (r *reader) function(item, op *node) string {
	if r.published {
		return ""
	}
	for _, n := range []*node{op, item, r.root} {
		name := n.get(functionKey)
		if name == nil {
			continue
		}
		if !name.is(stringNode) || !definitionName.MatchString(name.text) {
			r.reportOnce(name, RuleFunction, "this is not the name of a function", "write the name of a definition with kind: lambda, in small letters, digits and dashes")
			return ""
		}
		return name.text
	}
	r.report(op, RuleFunction, "nothing says which function answers this call", "add "+functionKey+": <name of a lambda>, here, in the path, or at the top of the document")
	return ""
}

// reportOnce is report for a part of the document that several calls share.
func (r *reader) reportOnce(n *node, rule Rule, summary, hint string) {
	if !slices.ContainsFunc(r.found, func(f finding) bool { return f.at == n && f.Summary == summary }) {
		r.report(n, rule, summary, hint)
	}
}

const secureHint = "write security: [{<scheme>: []}] with a scheme of components.securitySchemes that has " + authKey + ": iam, or [{<scheme>: [<scope>]}] with one that has " + authKey + ": token"

// auth is the check of op's caller. Nothing may be open by accident: every way to write
// that a call needs no check, or that rdk could take for a check that it does not make, is
// an error, and an empty Auth comes only with one. The one way to open a call is that it names a
// scheme with x-rdk-auth: open itself (DD-56).
func (r *reader) auth(op *node) Auth {
	if r.published {
		return r.publishedAuth(op)
	}
	security := op.get("security")
	if security == nil {
		security = r.root.get("security")
	}
	if security == nil {
		r.report(op, RuleSecurity, "nothing says who may make this call, so it would be open to anyone", secureHint+", here or at the top of the document")
		return Auth{}
	}
	bad := func(n *node, summary, hint string) { r.reportOnce(n, RuleSecurity, summary, hint) }
	if !security.is(listNode) {
		bad(security, "security has to be a list", secureHint)
		return Auth{}
	}
	if len(security.items) == 0 {
		bad(security, "an empty security list opens the call to anyone", secureHint)
		return Auth{}
	}
	if len(security.items) > 1 {
		bad(security, "there is more than one way to be let in, and a route of AWS has one check", "keep one entry in the list")
	}
	var auth Auth
	for _, way := range security.items {
		if !way.is(mapNode) {
			bad(way, "an entry of security has to be a mapping with the name of a scheme", secureHint)
			continue
		}
		if len(way.items) == 0 {
			bad(way, "an empty entry in security opens the call to anyone", secureHint)
			continue
		}
		if len(way.items) > 1 {
			bad(way, "the entry asks for more than one scheme, and a route of AWS has one check", "keep one scheme")
		}
		for _, use := range way.items {
			if security.parent == r.root && r.isOpen(use) {
				continue // checkTop has reported it
			}
			auth = r.scheme(use)
		}
	}
	return auth
}

// scheme is the check of a scheme that a security entry uses.
func (r *reader) scheme(use *node) Auth {
	schemes := r.root.get("components").get("securitySchemes")
	scheme := schemes.get(use.key)
	if scheme == nil {
		r.reportOnce(use, RuleSecurity, fmt.Sprintf("there is no security scheme %q", use.key), "add it to components.securitySchemes, or correct the name")
		return Auth{}
	}
	if scheme = r.resolve(scheme); scheme == nil {
		return Auth{} // walk has reported the $ref, or resolve has
	}
	ext := scheme.get(authKey)
	if ext == nil {
		r.reportOnce(scheme, RuleSecurity, "the security scheme does not say how rdk checks the caller", "add "+authKey+": iam, for requests that a role signs, or "+authKey+": token, for requests with a login token")
		return Auth{}
	}
	switch check := r.authCheck(ext); check {
	case AuthIAM:
		if !use.is(listNode) || len(use.items) > 0 {
			r.reportOnce(use, RuleSecurity, "the check iam has no scopes, so these would not be checked", "write an empty list: []; scopes are for a scheme with "+authKey+": token")
		}
		return Auth{Check: check}
	case AuthToken:
		return r.token(scheme, use)
	case AuthOpen:
		if !use.is(listNode) || len(use.items) > 0 {
			r.reportOnce(use, RuleSecurity, "an open scheme has no scopes, as nobody is checked for them", "write an empty list: []; or name a scheme with "+authKey+": token, if the call is not for anyone")
			return Auth{}
		}
		return r.open(scheme)
	}
	return Auth{}
}

// poolOf is the user pool that a scheme with the check token names, or nil, reported once.
func (r *reader) poolOf(scheme *node) *node {
	pool := scheme.get(poolKey)
	if pool == nil {
		r.reportOnce(scheme, RuleToken, "the security scheme does not say which user pool's login tokens it takes", "add "+poolKey+": <name of a definition with kind: user-pool>")
		return nil
	}
	if !pool.is(stringNode) || !definitionName.MatchString(pool.text) {
		r.reportOnce(pool, RuleToken, "this is not the name of a user pool", "write the name of a definition with kind: user-pool, in small letters, digits and dashes")
		return nil
	}
	return pool
}

// token is the check of a login token, for a scheme and the scopes that an entry of security
// has for it. AWS lets in a token with any one of a route's scopes, and any token at all, an
// ID token too, if there is none. So there is exactly one.
func (r *reader) token(scheme, use *node) Auth {
	pool := r.poolOf(scheme)
	if pool == nil {
		return Auth{}
	}
	if r.pool == nil {
		r.pool = pool
	}
	if r.pool.text != pool.text {
		r.reportOnce(pool, RuleToken, fmt.Sprintf("a call takes tokens of the user pool %q, and another takes those of %q: an API has one pool", pool.text, r.pool.text), "use one pool for the whole document, or make an API for each")
		return Auth{}
	}
	switch {
	case !use.is(listNode):
		r.reportShape(use, "the scopes have to be a list")
		return Auth{}
	case len(use.items) == 0:
		r.reportOnce(use, RuleToken, "the call takes a login token and names no scope, so any token of the pool would do, also an ID token, which says who someone is and not what an app may do", "name one scope of the pool, as in [api]")
		return Auth{}
	case len(use.items) > 1:
		r.reportOnce(use, RuleToken, "the call names more than one scope, and AWS lets in a token with any one of them, where OpenAPI means all", "keep one scope")
		return Auth{}
	}
	scope := use.items[0]
	if !scope.is(stringNode) || scope.text == "" {
		r.reportOnce(scope, RuleToken, "this is not the name of a scope", "write one of the names under scopes in the user pool, as in [api]")
		return Auth{}
	}
	return Auth{Check: AuthToken, Pool: pool.text, Scope: scope.text, PoolAt: place(pool), ScopeAt: place(scope)}
}

func (r *reader) authCheck(ext *node) AuthCheck {
	if ext.is(stringNode) && slices.Contains(authChecks, ext.text) {
		return AuthCheck(ext.text)
	}
	r.reportOnce(ext, RuleSecurity, "rdk has no such check of the caller", "write "+authKey+": "+strings.Join(authChecks, " or ")+"; open lets anyone in, on purpose")
	return ""
}

// operationID reads the operation's id, and checks that no other call has it, or one that
// is the same in Go. Capitals do not count, as each call also has a file, and some file
// systems do not see them.
func (r *reader) operationID(op *node) (id, goName string) {
	n := op.get("operationId")
	if n == nil || n.is(stringNode) && n.text == "" {
		r.report(op, RuleOperation, "the operation has no operationId", "add one, such as modifyThreads: the name of its method in Go comes from it")
		return "", ""
	}
	if !n.is(stringNode) {
		r.reportShape(n, "operationId has to be text")
		return "", ""
	}
	goName = GoName(n.text)
	if goName == "" {
		r.report(n, RuleName, fmt.Sprintf("no name in Go can be made of the operationId %q", n.text), "use the letters a to z, and digits")
		return n.text, ""
	}
	key := strings.ToLower(goName)
	if r.ids == nil {
		r.ids = map[string]*node{}
	}
	other := r.ids[key]
	switch {
	case other == nil:
		r.ids[key] = n
	case other == n: // a path item that two paths share
		r.reportOnce(n, RuleOperation, fmt.Sprintf("two paths share the operation %q, and each call needs an id of its own", n.text), "write the path item out for each path")
	case other.text == n.text:
		r.report(n, RuleOperation, fmt.Sprintf("the operationId %q is on line %d too", n.text, other.line), "give each call an id of its own")
	default:
		r.report(n, RuleName, fmt.Sprintf("the operationId %q and %q, on line %d, are the same name in Go", n.text, other.text, other.line), "change one by more than its punctuation and capitals")
	}
	return n.text, goName
}

// headersNotParameters are the headers that OpenAPI says not to describe as parameters.
var headersNotParameters = []string{"accept", "content-type", "authorization"}

func (r *reader) parameters(item, op *node, path []segment) []Parameter {
	var nodes []*node         // where each is written, which can be a $ref
	known := map[string]int{} // the place in nodes, by where it is and its name
	for _, owner := range []*node{item, op} {
		list := owner.get("parameters")
		if list == nil {
			continue
		}
		if !list.is(listNode) {
			r.reportShape(list, "parameters has to be a list")
			continue
		}
		here := map[string]bool{}
		for _, n := range list.items {
			p := r.resolve(n)
			if !p.is(mapNode) {
				continue
			}
			key := p.textOf("in") + " " + p.textOf("name")
			if here[key] {
				r.reportOnce(n, RuleOperation, fmt.Sprintf("the parameter %q is there twice", p.textOf("name")), "remove one of them")
			}
			here[key] = true
			// An operation's parameter replaces the path's of the same name.
			if i, ok := known[key]; ok {
				nodes[i] = p
				continue
			}
			known[key] = len(nodes)
			nodes = append(nodes, p)
		}
	}

	var out []Parameter
	for _, n := range nodes {
		if p, ok := r.parameter(n); ok {
			out = append(out, p)
		}
	}
	for _, s := range path {
		if _, ok := known["path "+s.name]; s.name != "" && !ok {
			r.report(op, RulePath, fmt.Sprintf("the path has the variable {%s}, and no parameter describes it", s.name), fmt.Sprintf("add {name: %s, in: path, required: true, schema: {type: string}} to parameters", s.name))
		}
	}
	for _, p := range out {
		if p.In == InPath && path != nil && !slices.ContainsFunc(path, func(s segment) bool { return s.name == p.Name }) {
			r.report(op, RulePath, fmt.Sprintf("the parameter %q is in: path, and the path has no {%s}", p.Name, p.Name), "correct the name, or remove the parameter")
		}
	}
	order := []In{InPath, InQuery, InHeader}
	slices.SortStableFunc(out, func(a, b Parameter) int {
		return cmp.Compare(slices.Index(order, a.In), slices.Index(order, b.In))
	})
	return out
}

var headerName = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")

func (r *reader) parameter(n *node) (Parameter, bool) {
	p := Parameter{
		Name: n.textOf("name"), In: In(n.textOf("in")), Required: r.flag(n, "required", false),
		Description: n.textOf("description"), Example: r.example(n), At: place(n),
	}
	refuse := func(at *node, summary, hint string) (Parameter, bool) {
		r.reportOnce(at, RuleUnsupported, summary, hint)
		return p, false
	}
	style := "simple"
	switch p.In {
	case InPath:
		if !p.Required {
			r.reportOnce(n, RuleStructure, "a parameter in the path has to have required: true", "add it")
		}
	case InQuery:
		style = "form"
	case InHeader:
		if slices.Contains(headersNotParameters, strings.ToLower(p.Name)) {
			return refuse(n, fmt.Sprintf("OpenAPI ignores a parameter for the header %s", p.Name), "remove it: the body's content and the security say what these headers are")
		}
		if !headerName.MatchString(p.Name) {
			return refuse(n, fmt.Sprintf("%q cannot be the name of a header", p.Name), "correct the name")
		}
	case "cookie":
		return refuse(n, "rdk does not read parameters in cookies", "use a header, or a path with {name+}, whose code gets the whole request")
	default:
		r.reportShape(n, "in has to be path, query or header")
		return p, false
	}
	if p.Name == "" {
		r.reportShape(n, "a parameter has to have a name")
		return p, false
	}
	if s := n.get("style"); s != nil && s.text != style {
		return refuse(s, fmt.Sprintf("rdk reads parameters in the %s only in the style %s", p.In, style), "remove style")
	}
	for _, key := range []string{"allowReserved", "allowEmptyValue"} {
		if r.flag(n, key, false) {
			return refuse(n.get(key), "rdk does not follow "+key, "remove it")
		}
	}
	if content := n.get("content"); content != nil {
		return refuse(content, "rdk does not read a parameter that has content", "give it a schema, or move it to the body")
	}
	if n.get("schema") == nil {
		r.reportShape(n, "the parameter has no schema")
		return p, false
	}
	p.Schema = r.schema(n.get("schema"))
	if p.Schema == nil {
		return p, false
	}
	s := r.base(p.Schema)
	list := s != nil && s.Type == TypeArray
	if list {
		if p.In == InPath {
			return refuse(n.get("schema"), "rdk does not read a list in the path", "use the query, or the body")
		}
		s = r.base(s.Items)
	}
	if !r.isPlain(s) || r.nullable(p.Schema) || list && r.nullable(r.base(p.Schema).Items) {
		return refuse(n.get("schema"), "a parameter has to be a text, a number or a boolean, or a list of them, and cannot be null", "move it to the body")
	}
	if list && p.In == InQuery && !r.flag(n, "explode", true) {
		return refuse(n.get("explode"), "rdk does not read a list in the query as one value with commas",
			"leave explode out, so that each value has its own name, as in tags=a&tags=b: AWS's signer escapes every comma, so a value with a comma could not be told from two values")
	}
	return p, true
}

func (r *reader) requestBody(op *node) *Body {
	at := op.get("requestBody")
	if at == nil {
		return nil
	}
	n := r.resolve(at)
	if !n.is(mapNode) {
		if n != nil {
			r.reportShape(n, "requestBody has to be a mapping")
		}
		return nil
	}
	if op.key == "get" || op.key == "head" {
		r.report(at, RuleOperation, "a GET or HEAD cannot have a body: it may be lost on the way", "use the query, or another method")
		return nil
	}
	body := r.content(n)
	if body == nil {
		if len(n.get("content").keys()) == 0 {
			r.reportShape(n, "requestBody has no content")
		}
		return nil
	}
	body.Required = r.flag(n, "required", false)
	body.Description = n.textOf("description")
	return body
}

// content is the body that n, a request body or a response, describes. It is nil if there
// is none, or if something is wrong with it.
func (r *reader) content(n *node) *Body {
	content := n.get("content")
	if content == nil {
		return nil
	}
	if !content.is(mapNode) {
		r.reportShape(content, "content has to be a mapping")
		return nil
	}
	if len(content.items) == 0 {
		return nil
	}
	if len(content.items) > 1 {
		r.reportOnce(content, RuleUnsupported, "there is more than one content type, and rdk makes one type in Go for a body", "keep one")
		return nil
	}
	media := content.items[0]
	kind, params, err := mime.ParseMediaType(media.key)
	if err != nil || strings.Contains(kind, "*") || !strings.Contains(kind, "/") {
		r.reportOnce(media, RuleUnsupported, fmt.Sprintf("%q is not one content type", media.key), "write one, such as application/json")
		return nil
	}
	if charset, ok := params["charset"]; ok && !strings.EqualFold(charset, "utf-8") {
		r.reportOnce(media, RuleUnsupported, "rdk reads and writes text only in UTF-8", "remove the charset")
		return nil
	}
	if !media.is(mapNode) {
		r.reportShape(media, "this has to be a mapping")
		return nil
	}
	if e := media.get("encoding"); e != nil {
		r.reportOnce(e, RuleUnsupported, "rdk does not follow encoding", "remove it")
		return nil
	}
	body := &Body{ContentType: media.key, At: place(media)}
	schema := media.get("schema")
	if IsJSON(kind) {
		if schema == nil {
			r.reportOnce(media, RuleUnsupported, "the body has no schema, so rdk can neither check it nor make a type for it", "add a schema")
			return nil
		}
		if body.Schema = r.schema(schema); body.Schema == nil {
			return nil
		}
		return body
	}
	// A schema says nothing about bytes, but that they are bytes.
	if schema = r.resolve(schema); schema != nil {
		for _, item := range schema.items {
			plain := item.key == "type" && item.text == "string" || item.key == "format" && item.text == "binary"
			if !plain && !notes[item.key] && !strings.HasPrefix(item.key, "x-") {
				r.reportOnce(item, RuleUnsupported, fmt.Sprintf("rdk cannot check a body of type %s, which its code gets as bytes", kind), "write schema: {type: string, format: binary}, or use application/json")
				return nil
			}
		}
	}
	return body
}

// IsJSON reports whether a content type, without its parameters, is JSON.
func IsJSON(contentType string) bool {
	return contentType == "application/json" || strings.HasPrefix(contentType, "application/") && strings.HasSuffix(contentType, "+json")
}

var statusKey = regexp.MustCompile(`^([2-5][0-9][0-9]|[2-5]XX|default)$`)

func (r *reader) replies(op *node) []Reply {
	n := op.get("responses")
	var out []Reply
	if n != nil && !n.is(mapNode) {
		r.reportShape(n, "responses has to be a mapping")
		return nil
	}
	for _, key := range n.keys() {
		if strings.HasPrefix(key, "x-") {
			continue
		}
		at := n.get(key)
		if !statusKey.MatchString(key) {
			r.report(at, RuleOperation, fmt.Sprintf("%q is not a status that a function can answer with", key), "use a status from 200 to 599, a range such as 4XX, or default")
			continue
		}
		response := r.resolve(at)
		if !response.is(mapNode) {
			if response != nil {
				r.reportShape(response, "a response has to be a mapping")
			}
			continue
		}
		reply := Reply{Status: key, Description: response.textOf("description"), Body: r.content(response), Headers: r.headers(response), At: place(at)}
		if reply.Body != nil && (key == "204" || key == "304") {
			r.report(at, RuleOperation, fmt.Sprintf("an answer with the status %s has no body", key), "remove its content, or use another status")
		}
		out = append(out, reply)
	}
	if len(out) == 0 && len(n.keys()) == 0 {
		r.report(op, RuleOperation, "the operation has no responses, so its code could not answer", "add them, such as '204': {description: Done}")
	}
	slices.SortFunc(out, func(a, b Reply) int { return cmp.Compare(a.Status, b.Status) })
	return out
}

func (r *reader) headers(response *node) []Header {
	list := response.get("headers")
	if list == nil {
		return nil
	}
	if !list.is(mapNode) {
		r.reportShape(list, "headers has to be a mapping")
		return nil
	}
	var out []Header
	seen := map[string]bool{}
	for _, item := range list.items {
		name := strings.ToLower(item.key)
		n := r.resolve(item)
		if !n.is(mapNode) {
			if n != nil {
				r.reportShape(n, "a header has to be a mapping")
			}
			continue
		}
		h := Header{Name: item.key, Description: n.textOf("description"), Required: r.flag(n, "required", false), At: place(item)}
		switch {
		case !headerName.MatchString(item.key):
			r.reportOnce(item, RuleUnsupported, fmt.Sprintf("%q cannot be the name of a header", item.key), "correct the name")
			continue
		case seen[name]:
			r.reportOnce(item, RuleName, fmt.Sprintf("the header %s is there twice: capitals do not count", item.key), "remove one of them")
			continue
		case name == "content-type" || name == "set-cookie" || name == "content-length":
			r.reportOnce(item, RuleUnsupported, fmt.Sprintf("rdk does not let a reply set the header %s", item.key), "remove it: content says what the type is, and a call with {name+} can set cookies")
			continue
		case n.get("schema") == nil:
			r.reportOnce(n, RuleUnsupported, "the header has no schema, so rdk cannot make a type for it", "add schema: {type: string}")
			continue
		}
		seen[name] = true
		h.Schema = r.schema(n.get("schema"))
		if h.Schema == nil {
			continue
		}
		if !r.isPlain(r.base(h.Schema)) || r.nullable(h.Schema) {
			r.reportOnce(n.get("schema"), RuleUnsupported, "a header of a reply has to be a text, a number or a boolean", "change the schema")
			continue
		}
		out = append(out, h)
	}
	return out
}
