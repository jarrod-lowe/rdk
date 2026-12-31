package openapi

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// The most that a limit on requests can be, for an API and for one open call: what AWS gives an
// account for all of its APIs together, unless it asks for more. The least is 1.
const (
	MaxRequestsPerSecond = 10000
	MaxBurst             = 5000
)

const openHint = "name the scheme in the security of each call that is open on purpose, and nowhere else"

// isOpen reports whether a use of a security scheme, in an entry of security, names one that is
// open to anyone.
func (r *reader) isOpen(use *node) bool {
	return r.schemeIsOpen(r.root.get("components").get("securitySchemes").get(use.key))
}

// schemeIsOpen also follows a $ref. It does not go through resolve, which would report one that
// leads back to itself for each caller.
func (r *reader) schemeIsOpen(scheme *node) bool {
	for range maxDepth {
		if scheme.get("$ref") == nil {
			break
		}
		scheme, _ = r.target(scheme.get("$ref"))
	}
	return scheme.textOf(authKey) == string(AuthOpen)
}

// checkTop refuses an open scheme at the top of the document, where it would open each call that
// says nothing of its caller. So an open call always says so itself.
func (r *reader) checkTop() {
	security := r.root.get("security")
	if r.published || !security.is(listNode) {
		return
	}
	for _, way := range security.items {
		if !way.is(mapNode) {
			continue
		}
		for _, use := range way.items {
			if r.isOpen(use) {
				r.reportOnce(use, RuleSecurity, "this would open every call that names no security of its own to anyone", openHint)
			}
		}
	}
}

// open is what a scheme that is open to anyone says: why, and how many requests each of its calls
// takes. It has no Check if something is wrong, which is reported once.
func (r *reader) open(scheme *node) Auth {
	auth := Auth{Check: AuthOpen, Reason: strings.TrimSpace(scheme.textOf("description"))}
	bad := func(n *node, rule Rule, summary, hint string) {
		r.reportOnce(n, rule, summary, hint)
		auth.Check = ""
	}
	if auth.Reason == "" {
		bad(scheme, RuleSecurity, "the security scheme opens calls to anyone, and does not say why", "add a description with the reason, for whoever reviews it")
	}
	if scheme.textOf("type") != "http" || scheme.textOf("scheme") != "none" {
		bad(scheme, RuleSecurity, "the security scheme opens calls to anyone, and looks like one that checks the caller", "write type: http and scheme: none beside "+authKey+": open")
	}
	for _, limit := range []struct {
		key  string
		most int
		to   *int
	}{{requestsKey, MaxRequestsPerSecond, &auth.RequestsPerSecond}, {burstKey, MaxBurst, &auth.Burst}} {
		n := scheme.get(limit.key)
		if n == nil {
			continue
		}
		v, ok := integer(n)
		// Every limit is under MaxInt32. It is here for CodeQL, which only counts a comparison
		// with a constant as a check that the number fits in an int.
		if !ok || v < 1 || v > math.MaxInt32 || v > int64(limit.most) {
			bad(n, RuleExtension, fmt.Sprintf("%s has to be a whole number from 1 to %d", limit.key, limit.most), "correct it, or leave it out to have the API's own setting; there is no value for no limit")
			continue
		}
		*limit.to = int(v)
	}
	return auth
}

// checkOpenCall refuses an open call that is wider than one call: whoever reads it could not see
// what it opens.
func (r *reader) checkOpenCall(op *node, c Call) {
	const hint = "write a call for each path and method that is open, or give this one a check of the caller"
	if c.CatchAll {
		r.report(op, RuleSecurity, "the call is open to anyone and takes any path from there on", hint)
	}
	if c.Method == AnyMethod {
		r.report(op, RuleSecurity, "the call is open to anyone and takes any method", hint)
	}
}

// publicSecurity is a list of security for the published document. A use of an open scheme is
// taken out, as OpenAPI's word for a call that asks for nothing is an empty list. In a document of
// OpenAPI 3.0 the scopes go too: see withoutScopes.
func (r *reader) publicSecurity(security *node) any {
	if !security.is(listNode) || !slices.ContainsFunc(security.items, func(way *node) bool { return way.is(mapNode) && slices.ContainsFunc(way.items, r.isOpen) }) {
		if !r.v31 && !r.published {
			return r.withoutScopes(security)
		}
		return security.value()
	}
	out := []any{} // an open call has no other scheme: see auth
	for _, way := range security.items {
		one := map[string]any{}
		for _, use := range way.items {
			if !r.isOpen(use) {
				one[use.key] = use.value()
			}
		}
		if len(one) > 0 || len(security.items) > 1 {
			out = append(out, one)
		}
	}
	return out
}
