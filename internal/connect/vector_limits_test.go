package connect

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// ofVectors is the limit own of a function, on a vector bucket called search. Without allowed it
// has none.
func ofVectors(t *testing.T, connected, allowed entries) (offer.Limit, []diag.Diagnostic) {
	t.Helper()
	fn := def("lambda", "fn", "fn.yaml", entriesOf("search", connected)...)
	fn.Attrs["input"], fn.Attrs["output"] = schema.TypeRef{AWS: "APIGatewayV2HTTPRequest"}, schema.TypeRef{AWS: "APIGatewayV2HTTPResponse"}
	if allowed != nil {
		fn.Limits = []parse.Limit{{Name: "own", Description: "d", Values: user("user"), Allow: entriesOf("search", allowed)}}
	}
	g, ds := Resolve([]parse.Definition{fn, def("vector-bucket", "search", "s.yaml")}, Names{})
	ds = slicesWithout(slicesWithout(ds, diag.CodeLimitPolicyUnchecked), diag.CodeEnvironmentSizeUnchecked) // no names here
	if len(ds) > 0 {
		return offer.Limit{}, ds
	}
	n, _ := g.Node("fn")
	if allowed == nil {
		return offer.Limit{}, nil
	}
	return n.Limits[0], nil
}

func on(profile, index string) map[string]any {
	if index == "" {
		return map[string]any{"profile": profile}
	}
	return map[string]any{"profile": profile, "index": index}
}

func TestConnectionsToAVectorBucket(t *testing.T) {
	for name, c := range map[string]struct {
		connected entries
		code      string // "" if it is fine
		field     string
		says      []string
	}{
		"each profile":            {entries{on("search", ""), on("fill", "a-*"), on("make-indexes", "a-*"), on("delete-indexes", "abc"), on("list-indexes", "")}, "", "", nil},
		"one profile twice":       {entries{on("search", "a-*"), on("search", "b-*")}, "", "", nil},
		"no profile":              {entries{{}}, diag.CodeMissingField, "profile", []string{"search (", "fill (", "make-indexes (", "delete-indexes (", "list-indexes ("}},
		"only an index":           {entries{{"index": "a-*"}}, diag.CodeMissingField, "profile", []string{"search (", "fill (", "make-indexes (", "delete-indexes (", "list-indexes ("}},
		"another profile":         {entries{on("read-write", "")}, diag.CodeFieldNotInChoices, "profile", []string{"search", "fill", "make-indexes", "delete-indexes", "list-indexes"}},
		"an index for listing":    {entries{on("list-indexes", "a-*")}, diag.CodeConnectionIndexRefused, "index", []string{"cannot limit it"}},
		"a wildcard inside":       {entries{on("search", "a*b")}, diag.CodeFieldBadFormat, "index", []string{"every index"}},
		"only a wildcard":         {entries{on("search", "*")}, diag.CodeFieldBadFormat, "index", []string{"every index"}},
		"a slash":                 {entries{on("search", "a/b")}, diag.CodeFieldBadFormat, "index", nil},
		"a variable of IAM's":     {entries{on("search", "${aws:username}")}, diag.CodeTemplateSyntax, "index", nil},
		"a name that is too long": {entries{on("search", strings.Repeat("a", 64))}, diag.CodeStringTooLong, "index", nil},
		"a number":                {entries{{"profile": "search", "index": 2026}}, diag.CodeNumberNotString, "index", nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := ofVectors(t, c.connected, nil)
			if c.code == "" {
				if len(ds) > 0 {
					t.Errorf("%+v", ds)
				}
				return
			}
			d := only(t, ds, c.code)
			if d.Field != "connections.search[0]."+c.field {
				t.Errorf("%+v", d)
			}
			for _, text := range c.says {
				if !strings.Contains(d.Summary+d.Hint, text) {
					t.Errorf("it does not say %q: %+v", text, d)
				}
			}
		})
	}
}

func TestThePolicyOfACallersIndex(t *testing.T) {
	const reads = `"s3vectors:GetIndex","s3vectors:GetVectors","s3vectors:ListVectors","s3vectors:QueryVectors"`
	statement := func(actions, index string) string {
		return `{"Effect":"Allow","Action":[` + actions + `],"Resource":"${env:SEARCH_VECTOR_BUCKET_ARN}/index/` + index + `"}`
	}
	for name, c := range map[string]struct {
		connected, allowed entries
		want               string
	}{
		"the caller's own":     {entries{on("search", "")}, entries{on("search", "${user}")}, statement(reads, "${user}")},
		"with a start":         {entries{on("search", "acct-*")}, entries{on("search", "acct-${user}")}, statement(reads, "acct-${user}")},
		"some of the caller's": {entries{on("search", "acct-*")}, entries{on("search", "acct-${user}-*")}, statement(reads, "acct-${user}-*")},
		"two profiles": {entries{on("search", ""), on("fill", "")}, entries{on("search", "${user}"), on("fill", "${user}")},
			statement(reads, "${user}") + "," + statement(`"s3vectors:DeleteVectors","s3vectors:GetIndex","s3vectors:PutVectors"`, "${user}")},
	} {
		got, ds := ofVectors(t, c.connected, c.allowed)
		if want := `{"Version":"2012-10-17","Statement":[` + c.want + "]}"; got.Policy != want {
			t.Errorf("%s: %+v\n%s\nwant\n%s", name, ds, got.Policy, want)
		}
	}
}

func TestALimitOnIndexesThatIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		connected, allowed entries
		code, field, says  string
	}{
		"listing":                    {entries{on("search", ""), on("list-indexes", "")}, entries{on("search", "${user}"), on("list-indexes", "")}, diag.CodeLimitTargetCannotNarrow, "limits.own.allow.search[1].profile", "all callers' indexes"},
		"listing the caller's own":   {entries{on("list-indexes", "")}, entries{on("list-indexes", "${user}")}, diag.CodeLimitTargetCannotNarrow, "limits.own.allow.search[0].profile", "all callers' indexes"},
		"another profile":            {entries{on("search", "")}, entries{on("fill", "${user}")}, diag.CodeLimitExceedsConnection, "", "does not allow s3vectors:DeleteVectors"},
		"wider than the connection":  {entries{on("search", "acct-*")}, entries{on("search", "${user}")}, diag.CodeLimitExceedsConnection, "", "on less"},
		"no profile":                 {entries{on("search", "")}, entries{{"index": "${user}"}}, diag.CodeMissingField, "limits.own.allow.search[0].profile", "list-indexes ("},
		"a wildcard after a value":   {entries{on("search", "")}, entries{on("search", "${user}*")}, diag.CodeLimitValueUnsafe, "limits.own.allow", "wildcard"},
		"a letter before a value":    {entries{on("search", "")}, entries{on("search", "acct${user}")}, diag.CodeLimitValueUnsafe, "limits.own.allow", "letter or digit"},
		"a wildcard before a value":  {entries{on("search", "")}, entries{on("search", "a*-${user}")}, diag.CodeFieldBadFormat, "limits.own.allow.search[0].index", ""},
		"a slash after a value":      {entries{on("search", "")}, entries{on("search", "${user}/x")}, diag.CodeFieldBadFormat, "limits.own.allow.search[0].index", ""},
		"nothing of the caller":      {entries{on("search", "")}, entries{on("search", "")}, diag.CodeLimitValueUnused, "limits.own.values.user", ""},
		"a value that nobody has":    {entries{on("search", "")}, entries{on("search", "${user}-${usr}")}, diag.CodeLimitValueUndefined, "limits.own.allow.search[0].index", `"user"`},
		"a value where the kind has": {entries{on("search", "")}, entries{on("${user}", "${user}")}, diag.CodeFieldNotInChoices, "limits.own.allow.search[0].profile", ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := ofVectors(t, c.connected, c.allowed)
			d := only(t, ds, c.code)
			if c.field != "" && d.Field != c.field || !strings.Contains(d.Summary+d.Hint, c.says) {
				t.Errorf("%+v", d)
			}
		})
	}
}
