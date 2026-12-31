package dynamodbtable

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func attrs(partition, sort, expiry string) map[string]any {
	return map[string]any{"partition_key": partition, "sort_key": sort, "expiry": expiry}
}

func TestTheNamesOfAttributes(t *testing.T) {
	long := strings.Repeat("é", 127) + "a" // 255 bytes
	for _, ok := range []map[string]any{
		attrs("PK", "SK", "ttl"), attrs("a", "b", "c"), attrs("pk", "PK", "Pk"), attrs("#x", "a:b", "with space"), attrs(long, "SK", "ttl"),
	} {
		if fe := validate(ok); fe != nil {
			t.Errorf("%v: %+v", ok, fe)
		}
	}
	for name, tt := range map[string]struct {
		attrs       map[string]any
		code, field string
	}{
		"the keys are the same":  {attrs("ID", "ID", "ttl"), diag.CodeTableAttributeTwice, "sort_key"},
		"the partition key, ttl": {attrs("ttl", "SK", "ttl"), diag.CodeTableAttributeTwice, "expiry"},
		"the sort key, ttl":      {attrs("PK", "ttl", "ttl"), diag.CodeTableAttributeTwice, "expiry"},
		"a long partition key":   {attrs(long+"a", "SK", "ttl"), diag.CodeStringTooLong, "partition_key"},
		"a long sort key":        {attrs("PK", long+"a", "ttl"), diag.CodeStringTooLong, "sort_key"},
		"a long name for expiry": {attrs("PK", "SK", long+"a"), diag.CodeStringTooLong, "expiry"},
	} {
		if fe := validate(tt.attrs); fe == nil || fe.Code != tt.code || fe.Field != tt.field || fe.Hint == "" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

func TestModuleCall(t *testing.T) {
	in := map[string]any{"name": "main", "description": "d", "partition_key": "PK", "sort_key": "SK", "expiry": "ttl", "capacity_policy": "small", "backup_policy": "personal", "deletion_protection": false}
	got, err := New().ModuleCall(in)
	if want := map[string]any{"description": "d", "partition_key": "PK", "sort_key": "SK", "expiry": "ttl", "deletion_protection": false}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	got["description"] = "changed"
	if in["description"] != "d" {
		t.Error("it changed the caller's map")
	}
}

// rdk's own values are in the module and in the schema, which rdk explain and the README go
// by. They must be the same.
func TestTheModuleHasRdksOwnValues(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{capacityField, backupField} {
		f, _ := New().Schema().Field(field)
		_, block, _ := strings.Cut(string(b), `variable "`+f.EntryBlock()+`" {`)
		block, _, _ = strings.Cut(block, "\n}")
		if n := strings.Count(block, "optional("); n == 0 || n != len(f.Entry) {
			t.Errorf("the module takes %d settings for %s, and an entry has %d", n, field, len(f.Entry))
		}
		for _, e := range f.Entry {
			want := e.Name + ` *= optional\(string, "` + fmt.Sprint(e.RdkDefault) + `"\)`
			if e.RdkDefault == nil {
				want = e.Name + ` *= optional\(number\)`
			}
			if !regexp.MustCompile(want).MatchString(block) {
				t.Errorf("%s is not %v in the module", e.Name, e.RdkDefault)
			}
		}
	}
	_, block, _ := strings.Cut(string(b), `variable "deletion_protection" {`)
	if block, _, _ = strings.Cut(block, "\n}"); !regexp.MustCompile(`default +=\s` + fmt.Sprint(defaultProtection)).MatchString(block) {
		t.Errorf("deletion_protection is not %v in the module", defaultProtection)
	}
}

func rowsField(t *testing.T) schema.Field {
	t.Helper()
	settings := New().Offer().Settings
	i := slices.IndexFunc(settings, func(f schema.Field) bool { return f.Name == "rows" })
	if i < 0 {
		t.Fatal("no rows")
	}
	return settings[i]
}

func TestWhatARowCanBe(t *testing.T) {
	f := rowsField(t)
	if !f.Unique || !f.NotEmpty || !f.InLimit || f.Default != nil || f.Item.MaxLen != 2048 {
		t.Errorf("%+v", f)
	}
	pattern := regexp.MustCompile(f.Item.Pattern)
	for _, ok := range []string{"ACCTS", "A#*", "A#1#*", "LOGIN#x@y.example", "a b", "a/b", "*x"[1:], `a\b`, "é", "ÿ*", "~", "a[b]{c}", "12"} {
		if !pattern.MatchString(ok) {
			t.Errorf("%q is refused", ok)
		}
	}
	for _, bad := range []string{"", "*", "**", "A**", "*A", "A*B", "A*B*", "A?", "?", "$", "A#$", "${aws:username}", "A#${account}#*", "a\nb", "a\n", "a\tb", "a\x7f", "\u0085", "Ā", "写真", "a*\n"} {
		if pattern.MatchString(bad) {
			t.Errorf("%q is taken", bad)
		}
	}
}

var (
	reads  = []string{"dynamodb:BatchGetItem", "dynamodb:ConditionCheckItem", "dynamodb:GetItem", "dynamodb:Query"}
	writes = []string{"dynamodb:BatchWriteItem", "dynamodb:DeleteItem", "dynamodb:PutItem", "dynamodb:UpdateItem"}
	all    = append(slices.Clone(reads), writes...)
)

func TestStatements(t *testing.T) {
	held := func(rows ...string) []perm.Operator {
		return []perm.Operator{
			{Name: "ForAllValues:StringLike", Keys: []perm.Key{{Name: "dynamodb:LeadingKeys", Values: rows}}},
			{Name: "Null", Keys: []perm.Key{{Name: "dynamodb:LeadingKeys", Values: []string{"false"}}}},
		}
	}
	for name, tt := range map[string]struct {
		profile   string
		rows      []string
		actions   []string
		condition []perm.Operator
	}{
		"read-only":            {"read-only", nil, reads, nil},
		"read-write":           {"read-write", nil, all, nil},
		"read-only, some rows": {"read-only", []string{"LOGIN#*", "ACCTS"}, reads, held("ACCTS", "LOGIN#*")},
		"read-write, one row":  {"read-write", []string{"ACCTS"}, all, held("ACCTS")},
	} {
		given := slices.Clone(tt.rows)
		got, err := Statements(tt.profile, given)
		want := []offer.IdentityPolicy{{Effect: "Allow", Actions: tt.actions, Resources: []offer.Value{offer.RefTo("arn", "")}, Condition: tt.condition}}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		if !slices.Equal(given, tt.rows) {
			t.Errorf("%s: it changed the caller's rows", name)
		}
		got[0].Actions[0] = "changed"
	}
	if again, _ := Statements("read-only", nil); again[0].Actions[0] != reads[0] {
		t.Error("a caller can change what every table allows")
	}
	if _, err := Statements("admin", nil); err == nil {
		t.Error("want an error for a profile outside the choices (an rdk bug, not a user error)")
	}
}

// The query for a caller's ids needs what a connection to those rows gives, and nothing else.
func TestRowTable(t *testing.T) {
	got := New().RowTable(map[string]any{"partition_key": "P", "sort_key": "S", "expiry": "e"}, "LOGIN#${token.sub}")
	connection, err := Statements("read-only", []string{"LOGIN#${token.sub}"})
	if err != nil {
		t.Fatal(err)
	}
	connection[0].Actions = []string{"dynamodb:Query"}
	if want := (offer.RowTable{PartitionKey: "P", SortKey: "S", Expiry: "e", Name: "name", Needs: connection, Writes: writes}); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
	if !slices.Contains(New().Outputs(nil), got.Name) {
		t.Errorf("a table has no output %q", got.Name)
	}
}

func effects(t *testing.T, names []string, caps ...offer.Capability) (policies int, pairs map[string]offer.Length) {
	t.Helper()
	got, err := New().Effects("main", nil, map[string]any{"profile": "read-write", "rows": []string{"A#*"}}, names, caps)
	if err != nil {
		t.Fatal(err)
	}
	pairs = map[string]offer.Length{}
	for _, e := range got {
		if err := e.Valid(); err != nil {
			t.Error(err)
		}
		if p, ok := e.Policy(); ok {
			policies++
			if len(p.Condition) != 2 {
				t.Errorf("the rows are not in %+v", p)
			}
		}
		if kv, ok := e.Pair(); ok {
			pairs[kv.Key] = kv.ValueLength
		}
	}
	return policies, pairs
}

func TestEffects(t *testing.T) {
	if n, pairs := effects(t, nil, offer.Principal); n != 1 || len(pairs) != 0 {
		t.Errorf("%d, %v", n, pairs)
	}
	short, long := len("arn:aws:dynamodb:us-east-1:123456789012:table/"), len("arn:aws-us-gov:dynamodb::123456789012:table/")+naming.MaxRegionLength
	for name, tt := range map[string]struct {
		names []string
		want  map[string]offer.Length
	}{
		"known":       {[]string{"demo-dev-main", "demo-stage-main"}, map[string]offer.Length{"table_name": offer.Between(13, 15), "table_arn": offer.Between(short+13, long+15)}},
		"none":        {nil, map[string]offer.Length{"table_name": offer.AtLeast(3), "table_arn": offer.AtLeast(short + 3)}},
		"one unknown": {[]string{"demo-dev-main", ""}, map[string]offer.Length{"table_name": offer.AtLeast(3), "table_arn": offer.AtLeast(short + 3)}},
	} {
		if n, got := effects(t, tt.names, offer.Principal, offer.KeyValue); n != 1 || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %d, %+v, want %+v", name, n, got, tt.want)
		}
	}
}

func TestEdge(t *testing.T) {
	for want, settings := range map[string]map[string]any{
		"reads and writes rows of":      {"profile": "read-write"},
		"reads and writes some rows of": {"profile": "read-write", "rows": []string{"A#*"}},
		"reads some rows of":            {"profile": "read-only", "rows": []string{"A#*"}},
	} {
		if e := New().Edge(nil, settings); e.Description != want || e.Valid() != nil {
			t.Errorf("%+v, want %s", e, want)
		}
	}
	if e := New().Edge(nil, map[string]any{"profile": "read-only"}); e.Data != offer.DataToConsumer {
		t.Errorf("%+v", e)
	}
}

func TestNameNeeds(t *testing.T) {
	got, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	n := got[0]
	if n.Input != "name" || n.Label != "table" || n.Namespace != "aws/dynamodb-table/123456789012/ap-southeast-2" || n.Suffix != "" ||
		n.Shape.Global || n.Shape.MinLength != 3 || n.Shape.MaxLength != 255 || n.Shape.Valid() != nil {
		t.Errorf("%+v", n)
	}
}
