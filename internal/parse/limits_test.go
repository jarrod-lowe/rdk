package parse

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// fakeLimiter is a fakeConsumer that also takes limits.
type fakeLimiter struct{ fakeConsumer }

func (fakeLimiter) Name() string                                                  { return "fake-limiter" }
func (fakeLimiter) Generate(map[string]any, emit.Context, emit.Emitter) error     { return nil }
func (fakeLimiter) GoRequires() []emit.GoRequire                                  { return nil }
func (fakeLimiter) LimitPolicies() []offer.IdentityPolicy                         { return nil }
func (fakeLimiter) LimitGoRequires(bool) []emit.GoRequire                         { return nil }
func (fakeLimiter) CheckLimits(map[string]any, []offer.Limit) []schema.FieldError { return nil }

var _ kind.Limiter = fakeLimiter{}

func parseLimiter(t *testing.T, body string) (Definition, error) {
	t.Helper()
	defs, _, err := parseDir(memWith(t, map[string]string{
		"config.yaml": goodConfig,
		"c.yaml":      "kind: fake-limiter\nname: files\n" + body,
	}), "rdk", func(name string) (kind.Kind, bool) {
		if name == "fake-limiter" {
			return fakeLimiter{}, true
		}
		return kind.Lookup(name)
	})
	for _, d := range defs {
		if d.Name == "files" {
			return d, err
		}
	}
	return Definition{}, err
}

func TestLimitsAreTypedAndSorted(t *testing.T) {
	d, err := parseLimiter(t, `limits:
  own-files:
    description: The caller's own
    values:
      user: { from: token.sub }
      tenant: { from: "token.https://example.com/tenant.id" }
      job: { from: caller.role }
      Order_1: { from: input.orderId }
    allow:
      uploads:
        - folder: "a/${user}/"
        - {}
      archive: [{}]
  all:
    description: d
    values: { u: { from: token.sub } }
    allow: { uploads: [{}] }
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []Limit{
		{Name: "all", Description: "d", Line: 16, Values: []offer.LimitValue{{Name: "u", Source: offer.FromToken, Detail: "sub"}},
			Allow: []Connection{{Target: "uploads", Settings: map[string]any{}, Line: 19}}},
		{Name: "own-files", Description: "The caller's own", Line: 4, Values: []offer.LimitValue{
			{Name: "Order_1", Source: offer.FromInput, Detail: "orderId"},
			{Name: "job", Source: offer.FromCaller, Detail: "role"},
			{Name: "tenant", Source: offer.FromToken, Detail: "https://example.com/tenant.id"},
			{Name: "user", Source: offer.FromToken, Detail: "sub"},
		}, Allow: []Connection{
			{Target: "archive", Settings: map[string]any{}, Line: 15},
			{Target: "uploads", Settings: map[string]any{"folder": "a/${user}/"}, Line: 12},
			{Target: "uploads", Entry: 1, Settings: map[string]any{}, Line: 12},
		}},
	}
	if !reflect.DeepEqual(d.Limits, want) {
		t.Errorf("Limits = %+v\nwant     %+v", d.Limits, want)
	}
	if _, there := d.Attrs["limits"]; there {
		t.Error("limits leaked into Attrs")
	}
}

func TestALimitWithIDsFromRows(t *testing.T) {
	d, err := parseLimiter(t, `limits:
  one-account:
    description: d
    values:
      account:
        from: rows
        in: main
        partition: "L#${token.sub}#${token.iss}#${token.sub}#${caller.role}#${input.shop}"
        sort: "ACCT#1#${account}"
      user: { from: token.sub }
    allow: { main: [{}] }
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []offer.LimitValue{
		{Name: "account", Source: offer.FromRows, Rows: &offer.LimitRows{In: "main", Partition: "L#${token.sub}#${token.iss}#${token.sub}#${caller.role}#${input.shop}", Sort: "ACCT#1#", Values: []offer.LimitValue{
			{Name: "caller.role", Source: offer.FromCaller, Detail: "role"}, {Name: "input.shop", Source: offer.FromInput, Detail: "shop"},
			{Name: "token.iss", Source: offer.FromToken, Detail: "iss"}, {Name: "token.sub", Source: offer.FromToken, Detail: "sub"},
		}}},
		{Name: "user", Source: offer.FromToken, Detail: "sub"},
	}
	if got := d.Limits[0].Values; !reflect.DeepEqual(got, want) || !d.HasRowLimits() || got[0].From() != "rows" {
		t.Errorf("values = %+v, %+v", got, got[0].Rows)
	}
	if d, err = parseLimiter(t, "limits: { own: { description: d, values: { user: { from: token.sub } }, allow: { main: [{}] } } }\n"); err != nil || d.HasRowLimits() {
		t.Errorf("a limit without rows has some: %v", err)
	}
}

// A value can be what the path names, also beside an id from rows, and a limit can have none.
func TestALimitByThePathAndOneForAll(t *testing.T) {
	d, err := parseLimiter(t, `limits:
  addresses:
    description: d
    allow: { main: [{}] }
  one-account:
    description: d
    values:
      account: { from: path.acct }
      dotted: { from: path.a.b-c_1 }
      team: { from: rows, in: main, partition: "L#${caller.role}", sort: "T#${team}" }
    allow: { main: [{}] }
`)
	if err != nil {
		t.Fatal(err)
	}
	if d.Limits[0].Values != nil || len(d.Limits[0].Allow) != 1 {
		t.Errorf("the limit for all = %+v", d.Limits[0])
	}
	got := d.Limits[1].Values
	want := []offer.LimitValue{{Name: "account", Source: offer.FromPath, Detail: "acct"}, {Name: "dotted", Source: offer.FromPath, Detail: "a.b-c_1"}}
	if len(got) != 3 || !reflect.DeepEqual(got[:2], want) || got[0].From() != "path.acct" || got[2].Source != offer.FromRows {
		t.Errorf("values = %+v", got)
	}
}

func TestLimitsThatAreWrong(t *testing.T) {
	limit := func(more string) string { return "limits:\n  own:\n    description: d\n" + more }
	const value, allow = "    values: { user: { from: token.sub } }\n", "    allow: { uploads: [{}] }\n"
	from := func(from string) string { return limit("    values: { user: { from: " + from + " } }\n" + allow) }
	rows := func(more string) string { return limit("    values: { user: { from: rows, " + more + " } }\n" + allow) }
	for name, c := range map[string]struct{ body, code, field, says string }{
		"not a mapping":            {"limits: [a]\n", diag.CodeBadLimits, "limits", ""},
		"null":                     {"limits:\n", diag.CodeBadLimits, "limits", ""},
		"empty":                    {"limits: {}\n", diag.CodeBadLimits, "limits", ""},
		"a bad name":               {"limits:\n  Own: {}\n", diag.CodeBadLimits, "limits.Own", ""},
		"a limit not a mapping":    {"limits:\n  own: x\n", diag.CodeBadLimits, "limits.own", ""},
		"no description":           {"limits:\n  own:\n" + value + allow, diag.CodeMissingField, "limits.own.description", ""},
		"an empty description":     {"limits:\n  own:\n    description: \"\"\n" + value + allow, diag.CodeEmptyField, "limits.own.description", ""},
		"a placeholder in words":   {"limits:\n  own:\n    description: ${user}\n" + value + allow, diag.CodeTemplateSyntax, "limits.own.description", ""},
		"an unknown field":         {limit(value + allow + "    alow: {}\n"), diag.CodeUnknownField, "limits.own.alow", `"allow"`},
		"empty values":             {limit("    values: {}\n" + allow), diag.CodeBadLimits, "limits.own.values", "leave values out"},
		"values of nothing":        {limit("    values:\n" + allow), diag.CodeBadLimits, "limits.own.values", ""},
		"values not a mapping":     {limit("    values: [a]\n" + allow), diag.CodeBadLimits, "limits.own.values", ""},
		"a bad value name":         {limit("    values: { \"env:X\": { from: token.sub } }\n" + allow), diag.CodeBadLimits, "limits.own.values.env:X", ""},
		"a value not a mapping":    {limit("    values: { user: token.sub }\n" + allow), diag.CodeBadLimits, "limits.own.values.user", "from: token.sub"},
		"no source":                {limit("    values: { user: {} }\n" + allow), diag.CodeMissingField, "limits.own.values.user.from", ""},
		"an unknown field of one":  {limit("    values: { user: { form: token.sub } }\n" + allow), diag.CodeUnknownField, "limits.own.values.user.form", `"from"`},
		"no allow":                 {limit(value), diag.CodeMissingField, "limits.own.allow", ""},
		"empty allow":              {limit(value + "    allow: {}\n"), diag.CodeBadLimits, "limits.own.allow", ""},
		"allow not a mapping":      {limit(value + "    allow: [a]\n"), diag.CodeBadLimits, "limits.own.allow", ""},
		"a bad target":             {limit(value + "    allow: { Up: [{}] }\n"), diag.CodeBadLimits, "limits.own.allow.Up", ""},
		"a target with no entries": {limit(value + "    allow: { uploads: [] }\n"), diag.CodeBadLimits, "limits.own.allow.uploads", ""},
		"a target not a list":      {limit(value + "    allow: { uploads: {} }\n"), diag.CodeBadLimits, "limits.own.allow.uploads", ""},
		"an entry not a mapping":   {limit(value + "    allow: { uploads: [{}, x] }\n"), diag.CodeBadLimits, "limits.own.allow.uploads[1]", ""},

		"rows of nothing":                 {from("rows"), diag.CodeMissingField, "limits.own.values.user.in", "the table"},
		"rows with a second part":         {from("rows.id"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", "in: <table>"},
		"rows as a mapping":               {from("{ rows: { table: x } }"), diag.CodeFieldNotString, "limits.own.values.user.from", ""},
		"nearly rows":                     {from("row"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", `"rows"`},
		"rows with no partition":          {rows("in: main, sort: 'ACCT#${user}'"), diag.CodeMissingField, "limits.own.values.user.partition", ""},
		"rows with no sort":               {rows("in: main, partition: '${token.sub}'"), diag.CodeMissingField, "limits.own.values.user.sort", ""},
		"rows with another field":         {rows("table: main"), diag.CodeUnknownField, "limits.own.values.user.table", "in, partition, sort"},
		"rows in what is no name":         {rows("in: Main, partition: '${token.sub}', sort: 'ACCT#${user}'"), diag.CodeFieldNotIdentifier, "limits.own.values.user.in", ""},
		"a partition for all":             {rows("in: main, partition: ACCTS, sort: 'ACCT#${user}'"), diag.CodeBadLimits, "limits.own.values.user.partition", "same for all"},
		"a partition by a header":         {rows("in: main, partition: 'L#${header.x}', sort: 'ACCT#${user}'"), diag.CodeLimitSourceUnknown, "limits.own.values.user.partition", "header.x"},
		"a partition by rows":             {rows("in: main, partition: 'L#${rows.x}', sort: 'ACCT#${user}'"), diag.CodeLimitSourceUnknown, "limits.own.values.user.partition", ""},
		"a partition by the value":        {rows("in: main, partition: 'L#${user}', sort: 'ACCT#${user}'"), diag.CodeLimitSourceUnknown, "limits.own.values.user.partition", ""},
		"a partition by the session":      {rows("in: main, partition: 'L#${caller.session}', sort: 'ACCT#${user}'"), diag.CodeLimitSourceUnknown, "limits.own.values.user.partition", "caller.role"},
		"half a placeholder in partition": {rows("in: main, partition: 'L#${token.sub', sort: 'ACCT#${user}'"), diag.CodeTemplateSyntax, "limits.own.values.user.partition", ""},
		"a number for a partition":        {rows("in: main, partition: 1, sort: 'ACCT#${user}'"), diag.CodeFieldNotString, "limits.own.values.user.partition", ""},
		"a sort with no start":            {rows("in: main, partition: '${token.sub}', sort: '${user}'"), diag.CodeBadLimits, "limits.own.values.user.sort", "ACCT#${user}"},
		"a sort with no value":            {rows("in: main, partition: '${token.sub}', sort: 'ACCT#'"), diag.CodeBadLimits, "limits.own.values.user.sort", ""},
		"a sort with another value":       {rows("in: main, partition: '${token.sub}', sort: 'ACCT#${id}'"), diag.CodeBadLimits, "limits.own.values.user.sort", ""},
		"a sort with something after":     {rows("in: main, partition: '${token.sub}', sort: 'ACCT#${user}#'"), diag.CodeBadLimits, "limits.own.values.user.sort", ""},
		"a sort with two values":          {rows("in: main, partition: '${token.sub}', sort: '${token.sub}#${user}'"), diag.CodeBadLimits, "limits.own.values.user.sort", ""},
		"two values from rows":            {limit("    values:\n      user: { from: rows, in: main, partition: '${token.sub}', sort: 'A#${user}' }\n      zone: { from: rows, in: main, partition: '${token.sub}', sort: 'Z#${zone}' }\n" + allow), diag.CodeBadLimits, "limits.own.values.zone", "second"},
		"a table for another source":      {limit("    values: { user: { from: token.sub, in: main } }\n" + allow), diag.CodeUnknownField, "limits.own.values.user.in", "from: rows"},
		"a sort for another source":       {limit("    values: { user: { from: token.sub, sort: 'A#${user}' } }\n" + allow), diag.CodeUnknownField, "limits.own.values.user.sort", "from: rows"},
		"rows with no source":             {limit("    values: { user: { in: main, sort: a } }\n" + allow), diag.CodeMissingField, "limits.own.values.user.from", ""},
		"a partition by the path":         {rows("in: main, partition: 'L#${path.id}', sort: 'ACCT#${user}'"), diag.CodeLimitSourceUnknown, "limits.own.values.user.partition", "caller's own"},
		"no variable":                     {from("path"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", "path.id"},
		"the rest of a path":              {from("path.rest+"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", "one whole segment"},
		"a variable with its braces":      {from("\"path.{id}\""), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", "path.id"},
		"nearly a path":                   {from("pth.id"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", `"path"`},
		"another source":                  {from("header.x"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", "types"},
		"nearly a source":                 {from("tokn.sub"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", `"token"`},
		"no claim":                        {from("token"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", ""},
		"an empty claim":                  {from("token."), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", ""},
		"a claim in spaces":               {from("\"token.a b\""), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", ""},
		"the session":                     {from("caller.session"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", "caller.role"},
		"a deep field":                    {from("input.a.b"), diag.CodeLimitSourceUnknown, "limits.own.values.user.from", "top level"},
		"not a text":                      {from("1"), diag.CodeFieldNotString, "limits.own.values.user.from", ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseLimiter(t, c.body)
			if err == nil {
				t.Fatal("accepted")
			}
			d := diagOf(t, err)
			if d.Code != c.code || d.Field != c.field || d.File != "c.yaml" || !strings.Contains(d.Summary+d.Hint, c.says) {
				t.Errorf("%s at %s: %s; %s\nwant %s at %s, with %s", d.Code, d.Field, d.Summary, d.Hint, c.code, c.field, c.says)
			}
		})
	}
}

func TestOnlySomeKindsTakeLimits(t *testing.T) {
	_, err := parseConsumer(t, "limits: {}\n")
	if d := diagOf(t, err); d.Code != diag.CodeLimitsNotAccepted || d.Field != "limits" {
		t.Errorf("%v", err)
	}
	// And the others do not suggest it.
	_, err = parseConsumer(t, "limit: {}\n")
	if d := diagOf(t, err); d.Code != diag.CodeUnknownField || strings.Contains(d.Summary+d.Hint, "limits") {
		t.Errorf("%v", err)
	}
	_, err = parseLimiter(t, "limit: {}\n")
	if d := diagOf(t, err); d.Code != diag.CodeUnknownField || !strings.Contains(d.Summary, `did you mean "limits"`) {
		t.Errorf("%v", err)
	}
}

// A setting may hold a value only in a limit, and only if the target says so.
func TestThePlaceholdersOfALimitsSettings(t *testing.T) {
	fields := []schema.Field{
		{Name: "folder", Type: schema.StringType, InLimit: true, Description: "d", Example: "a/", Pattern: `^([a-z]+/)+$`, PatternHint: "folders that end with /"},
		{Name: "other", Type: schema.StringType, Description: "d", Example: "a"},
	}
	doc := map[string]any{"folder": "users/${user}/"}
	got, err := ValidateLimitSettings("f", "p", fields, doc)
	if err != nil || got["folder"] != "users/${user}/" {
		t.Errorf("%v, %v", got, err)
	}
	for name, c := range map[string]struct {
		doc  map[string]any
		code string
	}{
		"another setting":         {map[string]any{"other": "${user}"}, diag.CodeTemplateSyntax},
		"half a placeholder":      {map[string]any{"folder": "users/${user/"}, diag.CodeTemplateSyntax},
		"another template":        {map[string]any{"folder": "users/%{user}/"}, diag.CodeTemplateSyntax},
		"what the setting is not": {map[string]any{"folder": "users/${user}"}, diag.CodeFieldBadFormat},
		"not a text":              {map[string]any{"folder": 1}, diag.CodeFieldNotString},
	} {
		if _, err := ValidateLimitSettings("f", "p", fields, c.doc); err == nil || diagOf(t, err).Code != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	fields[0] = schema.Field{Name: "rows", Type: schema.ListType, Unique: true, NotEmpty: true, InLimit: true, Description: "d", Example: "[A]",
		Item: &schema.Field{Type: schema.StringType, Pattern: `^[A-Zx#]+\*?$`, PatternHint: "a key"}}
	doc = map[string]any{"rows": []any{"A#${a}#*", "A#${b}#*", "A#x#*"}}
	got, err = ValidateLimitSettings("f", "p", fields, doc)
	if want := []string{"A#${a}#*", "A#${b}#*", "A#x#*"}; err != nil || !reflect.DeepEqual(got["rows"], want) || !fields[0].Unique {
		t.Errorf("%v, %v", got, err)
	}
	if !reflect.DeepEqual(doc["rows"], []any{"A#${a}#*", "A#${b}#*", "A#x#*"}) {
		t.Errorf("it changed the definition: %v", doc)
	}
	for name, c := range map[string]struct {
		rows        any
		code, field string
	}{
		"a repeat":                {[]any{"A#${a}", "B", "A#${a}"}, diag.CodeListDuplicate, "p.rows[2]"},
		"half a placeholder":      {[]any{"B", "A#${a"}, diag.CodeTemplateSyntax, "p.rows[1]"},
		"what the setting is not": {[]any{"${a}*#"}, diag.CodeFieldBadFormat, "p.rows[0]"},
		"not a text":              {[]any{"A", 1}, diag.CodeFieldNotString, "p.rows[1]"},
		"nothing":                 {[]any{}, diag.CodeEmptyField, "p.rows"},
		"not a list":              {"${a}", diag.CodeFieldNotList, "p.rows"},
	} {
		_, err := ValidateLimitSettings("f", "p", fields, map[string]any{"rows": c.rows})
		if err == nil || diagOf(t, err).Code != c.code || diagOf(t, err).Field != c.field {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ValidateSettings("f", "p", fields, doc); err == nil || diagOf(t, err).Code != diag.CodeTemplateSyntax {
		t.Errorf("a connection may have a placeholder: %v", err)
	}
}
