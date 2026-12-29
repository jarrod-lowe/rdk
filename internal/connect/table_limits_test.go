package connect

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func entriesOf(target string, settings entries) []parse.Connection {
	var out []parse.Connection
	for i, s := range settings {
		c := conn(target, s)
		c.Entry = i
		out = append(out, c)
	}
	return out
}

// ofTable is the limit own of a function, on a real table called main.
func ofTable(t *testing.T, values []offer.LimitValue, connected, allowed entries) (offer.Limit, []diag.Diagnostic) {
	t.Helper()
	fn := def("lambda", "fn", "fn.yaml", append(entriesOf("main", connected), conn("photos", nil))...)
	fn.Attrs["input"], fn.Attrs["output"] = schema.TypeRef{AWS: "APIGatewayV2HTTPRequest"}, schema.TypeRef{AWS: "APIGatewayV2HTTPResponse"}
	fn.Limits = []parse.Limit{{Name: "own", Description: "d", Values: values, Allow: entriesOf("main", allowed)}}
	table := def("dynamodb-table", "main", "t.yaml")
	table.Attrs["partition_key"], table.Attrs["sort_key"], table.Attrs["expiry"] = "Part", "Sort", "gone"
	g, ds := Resolve([]parse.Definition{fn, table, def("s3-bucket", "photos", "p.yaml")}, Names{})
	ds = slicesWithout(ds, diag.CodeLimitPolicyUnchecked) // no names here
	if len(ds) > 0 {
		return offer.Limit{}, ds
	}
	n, _ := g.Node("fn")
	return n.Limits[0], nil
}

func rowsOf(rows ...any) map[string]any { return map[string]any{"rows": rows} }

func TestThePolicyOfACallersRows(t *testing.T) {
	const (
		reads = `"dynamodb:BatchGetItem","dynamodb:ConditionCheckItem","dynamodb:GetItem","dynamodb:Query"`
		all   = reads + `,"dynamodb:BatchWriteItem","dynamodb:DeleteItem","dynamodb:PutItem","dynamodb:UpdateItem"`
	)
	for name, c := range map[string]struct {
		allowed entries
		want    string
	}{
		"one row":        {entries{rowsOf("USER#${user}")}, statementOf(all, `"USER#${user}"`)},
		"what is under":  {entries{rowsOf("A#${user}#*")}, statementOf(all, `"A#${user}#*"`)},
		"a list":         {entries{rowsOf("USER#${user}", "ACCTS", "A#${user}#*")}, statementOf(all, `["A#${user}#*","ACCTS","USER#${user}"]`)},
		"two entries":    {entries{rowsOf("A#${user}#*"), {"profile": "read-only", "rows": []any{"ACCTS"}}}, statementOf(all, `"A#${user}#*"`) + "," + statementOf(reads, `"ACCTS"`)},
		"in other words": {entries{{"profile": "read-only", "rows": []any{"${user}"}}}, statementOf(reads, `"${user}"`)},
	} {
		// The connection is as wide as the table, or has the same entries.
		for _, connected := range []entries{{{}}, {rowsOf("USER#*", "A#*", "ACCTS")}} {
			if name == "in other words" {
				connected = entries{{}}
			}
			got, ds := ofTable(t, user("user"), connected, c.allowed)
			if want := `{"Version":"2012-10-17","Statement":[` + c.want + "]}"; got.Policy != want {
				t.Errorf("%s on %v: %+v\n%s\nwant\n%s", name, connected, ds, got.Policy, want)
			}
		}
	}
}

func statementOf(actions, rows string) string {
	return `{"Effect":"Allow","Action":[` + actions + `],"Resource":"${env:MAIN_TABLE_ARN}","Condition":{"ForAllValues:StringLike":{"dynamodb:LeadingKeys":` + rows + `},"Null":{"dynamodb:LeadingKeys":"false"}}}`
}

func TestALimitOnRowsThatIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		connected, allowed entries
		code, field, says  string
	}{
		"wider than the rows":         {entries{rowsOf("A#1#*")}, entries{rowsOf("A#${user}#*")}, diag.CodeLimitExceedsConnection, "", "on less"},
		"beside the rows":             {entries{rowsOf("A#*")}, entries{rowsOf("B#${user}")}, diag.CodeLimitExceedsConnection, "", "on less"},
		"one row beside the rows":     {entries{rowsOf("A#*")}, entries{rowsOf("A#${user}", "B")}, diag.CodeLimitExceedsConnection, "", "on less"},
		"one row where all are asked": {entries{rowsOf("A#1")}, entries{rowsOf("A#${user}")}, diag.CodeLimitExceedsConnection, "", "on less"},
		"all rows, and not some":      {entries{rowsOf("A#*")}, entries{{}, rowsOf("A#${user}")}, diag.CodeLimitExceedsConnection, "", "on less"},
		"writing where one can read":  {entries{{"profile": "read-only"}}, entries{rowsOf("A#${user}")}, diag.CodeLimitExceedsConnection, "", "does not allow dynamodb:BatchWriteItem"},
		"a wildcard after a value":    {entries{{}}, entries{rowsOf("A#${user}*")}, diag.CodeLimitValueUnsafe, "limits.own.allow", "wildcard"},
		"a letter before a value":     {entries{{}}, entries{rowsOf("A${user}#*")}, diag.CodeLimitValueUnsafe, "limits.own.allow", "letter or digit"},
		"two values side by side":     {entries{{}}, entries{rowsOf("A#${user}${user}")}, diag.CodeLimitValueUnsafe, "limits.own.allow", "beside another"},
		"a letter outside ASCII":      {entries{{}}, entries{rowsOf("é#${user}")}, diag.CodeLimitValueUnsafe, "limits.own.allow", "ASCII"},
		"a wildcard inside":           {entries{{}}, entries{rowsOf("A#*#${user}")}, diag.CodeFieldBadFormat, "limits.own.allow.main[0].rows[0]", ""},
		"an unknown value":            {entries{{}}, entries{rowsOf("A#${user}", "A#${usr}")}, diag.CodeLimitValueUndefined, "limits.own.allow.main[0].rows[1]", `"user"`},
		"a variable of IAM's":         {entries{{}}, entries{rowsOf("A#${user}", "${aws:username}")}, diag.CodeLimitValueUndefined, "limits.own.allow.main[0].rows[1]", ""},
		"the same row twice":          {entries{{}}, entries{rowsOf("A#${user}", "A#${user}")}, diag.CodeListDuplicate, "limits.own.allow.main[0].rows[1]", ""},
		"nothing of the caller":       {entries{{}}, entries{rowsOf("A#1")}, diag.CodeLimitValueUnused, "limits.own.values.user", ""},
		"the same entry twice":        {entries{{}}, entries{rowsOf("A#${user}"), rowsOf("A#${user}")}, diag.CodeConnectionMultiple, "limits.own.allow.main[1]", ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := ofTable(t, user("user"), c.connected, c.allowed)
			d := only(t, ds, c.code)
			if c.field != "" && d.Field != c.field || !strings.Contains(d.Summary+d.Hint, c.says) {
				t.Errorf("%+v", d)
			}
		})
	}
	// A connection has no caller.
	_, ds := ofTable(t, user("user"), entries{rowsOf("A#${user}")}, entries{rowsOf("A#${user}")})
	only(t, ds, diag.CodeTemplateSyntax)
}

// ids is a value from the rows of a target.
func ids(in, partition string) []offer.LimitValue {
	return []offer.LimitValue{{Name: "account", Source: offer.FromRows, Rows: &offer.LimitRows{In: in, Partition: partition, Sort: "ACCT#",
		Values: []offer.LimitValue{{Name: "token.sub", Source: offer.FromToken, Detail: "sub"}}}}}
}

func TestWhereACallersIDsAre(t *testing.T) {
	const login = "LOGIN#${token.sub}"
	account := entries{{"profile": "read-only", "rows": []any{"A#${account}#*"}}}
	for name, c := range map[string]struct {
		in, partition     string
		connected         entries
		code, field, says string // "" if it is fine
	}{
		"all rows":                {"main", login, entries{{}}, "", "", ""},
		"rows to read":            {"main", login, entries{rowsOf("A#*"), {"profile": "read-only", "rows": []any{"LOGIN#*"}}}, "", "", ""},
		"rows of nobody":          {"main", login, entries{rowsOf("A#*")}, diag.CodeLimitRowsNotReadable, "partition", `rows: ["LOGIN#*"]`},
		"rows of one login":       {"main", login, entries{rowsOf("A#*", "LOGIN#1")}, diag.CodeLimitRowsNotReadable, "partition", "read-only"},
		"rows below another":      {"main", login, entries{rowsOf("A#*", "LOGIN#x#*")}, diag.CodeLimitRowsNotReadable, "partition", ""},
		"rows that have no start": {"main", "${token.sub}", entries{rowsOf("A#*")}, diag.CodeLimitRowsNotReadable, "partition", "without rows"},
		"no connection":           {"other", login, entries{{}}, diag.CodeLimitNotConnected, "in", "add the connection"},
		"nearly a connection":     {"mian", login, entries{{}}, diag.CodeLimitNotConnected, "in", `"main"`},
		"a bucket":                {"photos", login, entries{{}}, diag.CodeLimitRowsNoTable, "in", "s3-bucket"},
		"a letter beside a value": {"main", "LOGIN${token.sub}", entries{{}}, diag.CodeLimitValueUnsafe, "", "letter or digit"},
	} {
		t.Run(name, func(t *testing.T) {
			values := ids(c.in, c.partition)
			l, ds := ofTable(t, values, c.connected, account)
			if values[0].Rows.Variable != "" {
				t.Error("it changed the definition")
			}
			if c.code != "" {
				d := only(t, ds, c.code)
				if want := strings.TrimSuffix("limits.own.values.account."+c.field, "."); d.Field != want || !strings.Contains(d.Summary+d.Hint, c.says) {
					t.Errorf("%+v", d)
				}
				return
			}
			if len(ds) > 0 {
				t.Fatalf("%+v", ds)
			}
			r := l.Values[0].Rows
			r.Table.Needs, r.Table.Writes = nil, nil
			if want := (offer.RowTable{PartitionKey: "Part", SortKey: "Sort", Expiry: "gone", Name: "name"}); r.Variable != "MAIN_TABLE_NAME" || !reflect.DeepEqual(r.Table, want) {
				t.Errorf("%+v", r)
			}
			if _, there := l.Variables["MAIN_TABLE_NAME"]; there || !strings.Contains(l.Policy, `"A#${account}#*"`) || strings.Contains(l.Policy, "LOGIN") {
				t.Errorf("the policy is %s, with %v", l.Policy, l.Variables)
			}
		})
	}
	// A connection with an error of its own is reported once.
	_, ds := ofTable(t, ids("main", login), entries{{"profile": "x"}}, account)
	only(t, ds, diag.CodeFieldNotInChoices)
}

// No limit of the function, whichever has the value, may write the rows that say what a caller has.
func TestNoLimitWritesTheRowsWithTheIDs(t *testing.T) {
	entry := func(profile string, rows ...any) map[string]any {
		out := map[string]any{"profile": profile}
		if len(rows) > 0 {
			out["rows"] = rows
		}
		return out
	}
	for name, c := range map[string]struct {
		entry   map[string]any
		target  string
		refused bool
	}{
		"other rows":           {entry("read-write", "A#${account}#*"), "main", false},
		"the same rows":        {entry("read-write", "LOGIN#${token}"), "main", true},
		"rows of the issuer":   {entry("read-write", "LOGIN#${iss}#*"), "main", true},
		"one login":            {entry("read-write", "LOGIN#i#ann"), "main", true},
		"a short start":        {entry("read-write", "L*"), "main", true},
		"a start of its own":   {entry("read-write", "LOGOUT#*"), "main", false},
		"too short a key":      {entry("read-write", "LOGIN#"), "main", false},
		"one of two rows":      {entry("read-write", "A#1", "LOGIN#*"), "main", true},
		"the whole table":      {entry("read-write"), "main", true},
		"the default":          {map[string]any{}, "main", true},
		"to read the rows":     {entry("read-only", "LOGIN#*"), "main", false},
		"to read all":          {entry("read-only"), "main", false},
		"all of another table": {entry("read-write"), "other", false},
	} {
		for _, second := range []bool{false, true} { // in the limit with the value, or in another
			t.Run(fmt.Sprint(name, second), func(t *testing.T) {
				fn := def("lambda", "fn", "fn.yaml", conn("main", nil), conn("other", nil))
				fn.Attrs["input"], fn.Attrs["output"] = schema.TypeRef{AWS: "APIGatewayV2HTTPRequest"}, schema.TypeRef{AWS: "APIGatewayV2HTTPResponse"}
				// Each value is used, whatever the entry is, by one that only reads.
				uses := entry("read-only", "U#${account}#${token}#${iss}")
				values := append(ids("main", "LOGIN#${token.iss}#${token.sub}"), user("token", "iss")...)
				values[0].Rows.Values = append(values[0].Rows.Values, offer.LimitValue{Name: "token.iss", Source: offer.FromToken, Detail: "iss"})
				first := parse.Limit{Name: "one", Description: "d", Values: values, Allow: entriesOf("main", entries{uses})}
				other := parse.Limit{Name: "two", Description: "d", Values: user("account", "token", "iss"), Allow: entriesOf("main", entries{uses})}
				at := &first
				if second {
					at = &other
				}
				more := conn(c.target, c.entry)
				if c.target == "main" {
					more.Entry = 1
				}
				at.Allow = append(at.Allow, more)
				fn.Limits = []parse.Limit{first, other}
				_, ds := Resolve([]parse.Definition{fn, def("dynamodb-table", "main", "t.yaml"), def("dynamodb-table", "other", "o.yaml")}, Names{})
				ds = slicesWithout(ds, diag.CodeLimitPolicyUnchecked)
				if !c.refused {
					if len(ds) > 0 {
						t.Errorf("%+v", ds)
					}
					return
				}
				d := only(t, ds, diag.CodeLimitRowsWritable)
				if d.Field != "limits."+at.Name+".allow.main[1]" || !strings.Contains(d.Summary, `"limits.one.values.account"`) || !strings.Contains(d.Hint, "read-only") {
					t.Errorf("%+v", d)
				}
			})
		}
	}
	// Without a value from rows, a limit may write them all.
	if _, ds := ofTable(t, user("user"), entries{{}}, entries{{}, rowsOf("LOGIN#${user}")}); len(ds) > 0 {
		t.Errorf("%+v", ds)
	}
}

func TestOverlap(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"", "", true}, {"a", "a", true}, {"a", "b", false}, {"a", "ab", false}, {"*", "", true}, {"a*", "*b", true}, {"a*c", "ab", false},
		{"a*x", "ab*", true}, {"a?", "ab", true}, {"a?", "a", false}, {"${u}#a", "b#${v}", true}, {"${u}#a", "b#c", false}, {"*a*", "b", false},
	} {
		if overlap(c.a, c.b) != c.want || overlap(c.b, c.a) != c.want {
			t.Errorf("overlap(%q, %q) is not %v both ways", c.a, c.b, c.want)
		}
	}
}
