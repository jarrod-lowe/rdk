package openapi

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// openScheme is the good open scheme, for the end of a document's security schemes.
const openScheme = "    anyone: {type: http, scheme: none, x-rdk-auth: open, description: An app needs this before a login}\n"

// openCall is a document with a call for roles, and one that anyone may make.
func openCall(version, scheme string, more ...string) string {
	return document(version, secure, "  /a: {get: "+op("a")+"}\n  /b: {get: "+op("b", append([]string{"security: [{anyone: []}]", "x-rdk-function: public"}, more...)...)+"}", "") + scheme
}

// Only the scheme says that a call is open, and it says why.
func TestAnOpenCall(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		for scheme, want := range map[string]Auth{
			openScheme: {Check: AuthOpen, Reason: "An app needs this before a login"},
			strings.Replace(openScheme, "x-rdk-auth: open", "x-rdk-auth: open, x-rdk-requests-per-second: 7, x-rdk-burst: 9", 1): {Check: AuthOpen, Reason: "An app needs this before a login", RequestsPerSecond: 7, Burst: 9},
			strings.Replace(openScheme, "x-rdk-auth: open", "x-rdk-auth: open, x-rdk-burst: 5000", 1):                            {Check: AuthOpen, Reason: "An app needs this before a login", Burst: 5000},
			"    anyone: {$ref: '#/components/securitySchemes/public'}\n" + strings.Replace(openScheme, "anyone:", "public:", 1): {Check: AuthOpen, Reason: "An app needs this before a login"},
		} {
			doc := mustParse(t, openCall(version, scheme))
			if diff := cmp.Diff(want, doc.Calls[1].Auth); diff != "" {
				t.Errorf("%s: %s", scheme, diff)
			}
			if doc.Calls[0].Auth.Check != AuthIAM || doc.CheckOf("public") != AuthOpen || doc.CheckOf("mail") != AuthIAM {
				t.Errorf("%+v", doc.Calls)
			}
		}
	}
}

func TestMistakesWithAnOpenCall(t *testing.T) {
	const at = "components.securitySchemes.anyone"
	scheme := func(from, to string) string {
		return openCall("3.1.0", strings.Replace(openScheme, from, to, 1))
	}
	const limited = "x-rdk-auth: open, x-rdk-requests-per-second: "
	any := func(path, method, more string) string {
		return document("3.1.0", secure, "  "+path+": {"+method+": "+op("a", "security: [{anyone: []}]"+more)+"}", "") + openScheme
	}
	for name, c := range map[string]struct {
		doc   string
		rule  Rule
		field string
		want  string
	}{
		"at the top": {document("3.1.0", "security: [{anyone: []}]\nx-rdk-function: mail", "  /a: {get: "+op("a")+", put: "+op("b")+"}", "") + openScheme,
			RuleSecurity, "security[0].anyone", "every call that names no security of its own"},
		"at the top, and no call uses it": {document("3.1.0", "security: [{anyone: []}]\nx-rdk-function: mail", "  /a: {get: "+op("a", "security: [{aws: []}]")+"}", "") + openScheme,
			RuleSecurity, "security[0].anyone", "every call that names no security of its own"},
		"the rest of a path":   {any("/{path+}", "get", ""), RuleSecurity, `paths["/{path+}"].get`, "takes any path"},
		"any method":           {any("/a", "x-amazon-apigateway-any-method", ""), RuleSecurity, `paths["/a"].x-amazon-apigateway-any-method`, "takes any method"},
		"no description":       {scheme(", description: An app needs this before a login", ""), RuleSecurity, at, "does not say why"},
		"an empty description": {scheme("An app needs this before a login", "' '"), RuleSecurity, at, "does not say why"},
		"no description, not used": {document("3.1.0", secure, "  /a: {get: "+op("a")+"}", "") + strings.Replace(openScheme, ", description: An app needs this before a login", "", 1),
			RuleSecurity, at, "does not say why"},
		"a hidden scheme": {openCall("3.1.0", "    anyone: {$ref: '#/components/x-more/s'}\n  x-more: {s: {type: http, scheme: none, x-rdk-auth: open}}\n"),
			RuleSecurity, "components.x-more.s", "does not say why"},
		"scopes":                {strings.Replace(openCall("3.1.0", openScheme), "anyone: []", "anyone: [api]", 1), RuleSecurity, `paths["/b"].get.security[0].anyone`, "has no scopes"},
		"it looks like a check": {scheme("scheme: none", "scheme: bearer"), RuleSecurity, at, "looks like one that checks the caller"},
		"it looks like a key":   {scheme("type: http, scheme: none", "type: apiKey, name: k, in: header"), RuleSecurity, at, "looks like one that checks the caller"},
		"or a role":             {strings.Replace(openCall("3.1.0", openScheme), "[{anyone: []}]", "[{anyone: []}, {aws: []}]", 1), RuleSecurity, `paths["/b"].get.security`, "more than one way"},
		"and a role":            {strings.Replace(openCall("3.1.0", openScheme), "[{anyone: []}]", "[{anyone: [], aws: []}]", 1), RuleSecurity, `paths["/b"].get.security[0]`, "more than one scheme"},
		"no requests":           {scheme("x-rdk-auth: open", limited+"0"), RuleExtension, at + ".x-rdk-requests-per-second", "a whole number from 1 to 10000"},
		"too many requests":     {scheme("x-rdk-auth: open", limited+"10001"), RuleExtension, at + ".x-rdk-requests-per-second", "a whole number from 1 to 10000"},
		"a part of a request":   {scheme("x-rdk-auth: open", limited+"0.5"), RuleExtension, at + ".x-rdk-requests-per-second", "a whole number from 1 to 10000"},
		"a text":                {scheme("x-rdk-auth: open", limited+"'5'"), RuleExtension, at + ".x-rdk-requests-per-second", "a whole number from 1 to 10000"},
		"nothing":               {scheme("x-rdk-auth: open", limited+"null"), RuleExtension, at + ".x-rdk-requests-per-second", "a whole number from 1 to 10000"},
		"too large a burst":     {scheme("x-rdk-auth: open", "x-rdk-auth: open, x-rdk-burst: 5001"), RuleExtension, at + ".x-rdk-burst", "a whole number from 1 to 5000"},
		"a limit for roles":     {strings.Replace(call("3.1.0"), "x-rdk-auth: iam", "x-rdk-auth: iam, x-rdk-burst: 5", 1), RuleExtension, "components.securitySchemes.aws.x-rdk-burst", "does nothing here"},
		"a limit for logins":    {strings.Replace(call("3.1.0"), "x-rdk-auth: token", "x-rdk-auth: token, x-rdk-requests-per-second: 5", 1), RuleExtension, "components.securitySchemes.login.x-rdk-requests-per-second", "does nothing here"},
		"a limit on a call":     {call("3.1.0", "x-rdk-burst: 5"), RuleExtension, `paths["/a"].post.x-rdk-burst`, "does nothing here"},
		"a limit misspelt":      {scheme("x-rdk-auth: open", "x-rdk-auth: open, x-rdk-bursts: 5"), RuleExtension, at + ".x-rdk-bursts", "rdk has no field"},
		"beside a call for roles": {strings.Replace(openCall("3.1.0", openScheme), "x-rdk-function: public", "x-rdk-function: mail", 1),
			RuleCallers, `paths["/b"].get`, `"mail" answers a call with the check iam already, and anyone may make this call`},
		"before a call for logins": {document("3.1.0", secure, "  /a: {get: "+op("a", "security: [{anyone: []}]")+"}\n  /b: {get: "+op("b", "security: [{login: [api]}]")+"}", "") + openScheme,
			RuleCallers, `paths["/b"].get`, `"mail" answers a call that anyone may make already, and this call has the check token`},
	} {
		t.Run(name, func(t *testing.T) {
			got := problems(t, c.doc, "api.yaml")
			n := 0
			for _, p := range got {
				if p.Rule == c.rule && p.Field == c.field && strings.Contains(p.Summary, c.want) && p.Line > 0 && p.Hint != "" {
					n++
				}
			}
			if n != 1 || len(got) != 1 {
				t.Errorf("want one %s at %s with %q:\n%v", c.rule, c.field, c.want, got)
			}
		})
	}
	// The call may be open on that path for other methods.
	mustParse(t, any(PublishedPath, "put", ""))
	if got := problems(t, any(PublishedPath, "get", ""), "api.yaml"); len(got) != 1 || got[0].Rule != RuleReserved {
		t.Error(got)
	}
}

// In the published document an open call says that it is open, in OpenAPI's own words, and nothing of
// how rdk was told is left.
func TestAnOpenCallIsPublished(t *testing.T) {
	const login = "    login: {type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people}\n"
	for name, text := range map[string]string{
		"3.0":           openCall("3.0.3", openScheme),
		"3.1":           openCall("3.1.0", openScheme),
		"by a $ref":     openCall("3.1.0", "    anyone: {$ref: '#/components/securitySchemes/public'}\n"+strings.Replace(openScheme, "anyone:", "public:", 1)),
		"in a callback": openCall("3.1.0", openScheme, "callbacks: {done: {'{$request.query.url}': {post: {security: [{anyone: []}], responses: {'204': {description: d}}}}}}"),
	} {
		d := mustParse(t, text)
		again := publishedAgain(t, d)
		if len(again.Calls) != 2 || again.Calls[0].Auth.Check != AuthIAM || again.Calls[1].Auth != (Auth{Unknown: UnknownOpen}) {
			t.Errorf("%s: %+v", name, again.Calls)
		}
		for _, gone := range []string{"anyone", "public", "none", "before a login", "x-rdk", "open\""} {
			if strings.Contains(string(d.Published), gone) {
				t.Errorf("%s: it still has %q:\n%s", name, gone, d.Published)
			}
		}
		if !strings.Contains(string(d.Published), `"security": []`) {
			t.Errorf("%s: it does not say that the call is open:\n%s", name, d.Published)
		}
	}
	// With no other scheme, the list of them goes too.
	alone := strings.Replace(openCall("3.1.0", openScheme), "    unmarked: {type: http, scheme: bearer}\n"+login, "", 1)
	alone = strings.Replace(alone, "    aws: {type: apiKey, name: Authorization, in: header, x-rdk-auth: iam}\n", "", 1)
	alone = strings.Replace(strings.Replace(alone, "security: [{aws: []}]\n", "", 1), "  /a: {get: "+op("a")+"}\n", "", 1)
	if d := mustParse(t, alone); strings.Contains(string(d.Published), "securitySchemes") || len(publishedAgain(t, d).Calls) != 1 {
		t.Errorf("%s", d.Published)
	}
	// So does the copy of a document that still has rdk's keys, which is another project's.
	copied, err := Canonical([]byte(openCall("3.1.0", openScheme)), "core.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if d := mustParse(t, openCall("3.1.0", openScheme)); string(copied.Published) != string(d.Published) {
		t.Error(cmp.Diff(string(d.Published), string(copied.Published)))
	}
}

// Nothing else than x-rdk-auth: open opens a call: not a scheme that only looks open.
func TestNothingElseOpensACall(t *testing.T) {
	for _, scheme := range []string{
		"    anyone: {type: http, scheme: none, description: d}\n",
		strings.Replace(openScheme, ": open", ": Open", 1), strings.Replace(openScheme, ": open", ": none", 1), strings.Replace(openScheme, ": open", ": [open]", 1),
		strings.Replace(openScheme, ": open", ": true", 1), strings.Replace(openScheme, "x-rdk-auth: open", "X-Rdk-Auth: open", 1),
		strings.Replace(openScheme, "anyone", "someone", 1),
	} {
		got := problems(t, openCall("3.1.0", scheme), "api.yaml")
		if !slices.ContainsFunc(got, func(p Problem) bool { return p.Rule == RuleSecurity }) {
			t.Errorf("%s: %v", scheme, got)
		}
	}
}
