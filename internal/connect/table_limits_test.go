package connect

import (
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
