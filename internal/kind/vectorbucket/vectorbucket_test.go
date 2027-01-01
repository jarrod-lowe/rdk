package vectorbucket

import (
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// A definition says what the bucket is for and what data is in it, and nothing else, and neither does the module offer to
// delete indexes.
func TestTheDefinitionAndTheModule(t *testing.T) {
	var fields []string
	for _, f := range New().Schema().Fields {
		fields = append(fields, f.Name)
	}
	if !slices.Equal(fields, []string{"name", "description", "data_classification"}) {
		t.Errorf("%v", fields)
	}
	got, err := New().ModuleCall(map[string]any{"name": "search", "description": "d"})
	if want := map[string]any{"description": "d"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	b, err := fs.ReadFile(New().ModuleFS(), "main.tf")
	if err != nil {
		t.Fatal(err)
	}
	if set := regexp.MustCompile(`(?m)^\s*(force_destroy|encryption_configuration)\b`).FindString(string(b)); set != "" {
		t.Errorf("the module has %s", set)
	}
}

func setting(t *testing.T, name string) schema.Field {
	t.Helper()
	settings := New().Offer().Settings
	i := slices.IndexFunc(settings, func(f schema.Field) bool { return f.Name == name })
	if i < 0 {
		t.Fatalf("no %s", name)
	}
	return settings[i]
}

func TestAProfileHasToBeGiven(t *testing.T) {
	f := setting(t, "profile")
	if !f.Required || f.Default != nil || !slices.Equal(f.Choices, []string{"search", "fill", "make-indexes", "delete-indexes", "list-indexes"}) {
		t.Errorf("%+v", f)
	}
	for _, c := range f.Choices { // the error for one that is missing has the description
		if !strings.Contains(f.Description, c+" (") {
			t.Errorf("the description does not say what %s is", c)
		}
	}
}

func TestWhatAnIndexCanBe(t *testing.T) {
	f := setting(t, "index")
	if f.Required || !f.InLimit || !f.RejectNumber || f.Default != nil || f.MaxLen != 63 {
		t.Errorf("%+v", f)
	}
	pattern := regexp.MustCompile(f.Pattern)
	for _, ok := range []string{"notes", "notes-2026", "a.b", "2026", "notes-*", "notes*", "n*", "a-.b", "x"} {
		if !pattern.MatchString(ok) {
			t.Errorf("%q is refused", ok)
		}
	}
	for _, bad := range []string{"", "*", "**", "n**", "*n", "n*n", "n*n*", "n?", "Notes", "a_b", "a/b", "a/*", "-a", ".a", "a-", "a.", "$", "${aws:username}", "a${x}", "a b", "é", "a\n", "a*\n", "a:b"} {
		if pattern.MatchString(bad) {
			t.Errorf("%q is taken", bad)
		}
	}
}

func TestStatements(t *testing.T) {
	want := map[string][]string{
		"search":         {"s3vectors:GetIndex", "s3vectors:GetVectors", "s3vectors:ListVectors", "s3vectors:QueryVectors"},
		"fill":           {"s3vectors:DeleteVectors", "s3vectors:GetIndex", "s3vectors:PutVectors"},
		"make-indexes":   {"s3vectors:CreateIndex", "s3vectors:GetIndex", "s3vectors:UpdateMetadataConfiguration"},
		"delete-indexes": {"s3vectors:DeleteIndex", "s3vectors:GetIndex"},
	}
	for profile, allowed := range want {
		for index, on := range map[string]string{"": "/index/*", "notes": "/index/notes", "notes-*": "/index/notes-*"} {
			got, err := Statements(profile, index)
			if want := []offer.IdentityPolicy{{Effect: "Allow", Actions: allowed, Resources: []offer.Value{offer.RefTo("arn", on)}}}; err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s on %q: %+v, %v", profile, index, got, err)
			}
			got[0].Actions[0] = "changed"
		}
	}
	// On the bucket, and not on an index.
	got, err := Statements("list-indexes", "")
	if want := []offer.IdentityPolicy{{Effect: "Allow", Actions: []string{"s3vectors:ListIndexes"}, Resources: []offer.Value{offer.RefTo("arn", "")}}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	if _, err := Statements("admin", ""); err == nil {
		t.Error("want an error for a profile outside the choices (an rdk bug, not a user error)")
	}
}

func TestSettingsThatDoNotGoTogether(t *testing.T) {
	for name, tt := range map[string]struct {
		profile, index string
		code, says     string // "" if it is fine
	}{
		"all indexes":           {"search", "", "", ""},
		"one index":             {"search", "abc", "", ""},
		"some indexes":          {"fill", "a*", "", ""},
		"the names of all":      {"list-indexes", "", "", ""},
		"the names of some":     {"list-indexes", "notes-*", diag.CodeConnectionIndexRefused, "AWS cannot limit it"},
		"the names of one":      {"list-indexes", "notes", diag.CodeConnectionIndexRefused, "all indexes"},
		"a name that is short":  {"search", "ab", diag.CodeFieldBadFormat, "3 to 63"},
		"a name that is a char": {"search", "a", diag.CodeFieldBadFormat, "3 to 63"},
	} {
		settings := map[string]any{"profile": tt.profile}
		if tt.index != "" {
			settings["index"] = tt.index
		}
		fe := New().CheckConnection("search", nil, settings, nil)
		if tt.code == "" {
			if fe != nil {
				t.Errorf("%s: %+v", name, fe)
			}
			continue
		}
		if fe == nil || fe.Code != tt.code || fe.Field != "index" || fe.Hint == "" || !strings.Contains(fe.Summary, tt.says) {
			t.Errorf("%s: %+v", name, fe)
		}
	}
}

func TestOnlyListingCannotBeInALimit(t *testing.T) {
	for _, profile := range setting(t, "profile").Choices {
		fe := New().CheckLimitEntry(map[string]any{"profile": profile})
		if profile != "list-indexes" {
			if fe != nil {
				t.Errorf("%s: %+v", profile, fe)
			}
		} else if fe == nil || fe.Code != diag.CodeLimitTargetCannotNarrow || fe.Field != "profile" || fe.Hint == "" || !strings.Contains(fe.Summary, "all callers' indexes") {
			t.Errorf("%+v", fe)
		}
	}
}

func effects(t *testing.T, names []string, caps ...offer.Capability) (policies int, pairs map[string]offer.Length) {
	t.Helper()
	got, err := New().Effects("search", nil, map[string]any{"profile": "search", "index": "notes-*"}, names, caps)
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
			if _, on, _ := p.Resources[0].Ref(); on != "/index/notes-*" {
				t.Errorf("the index is not in %+v", p)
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
	short, long := len("arn:aws:s3vectors:us-east-1:123456789012:bucket/"), len("arn:aws-us-gov:s3vectors::123456789012:bucket/")+naming.MaxRegionLength
	for name, tt := range map[string]struct {
		names []string
		want  map[string]offer.Length
	}{
		"known":       {[]string{"demo-dev-search", "demo-stage-search"}, map[string]offer.Length{"vector_bucket_name": offer.Between(15, 17), "vector_bucket_arn": offer.Between(short+15, long+17)}},
		"none":        {nil, map[string]offer.Length{"vector_bucket_name": offer.AtLeast(3), "vector_bucket_arn": offer.AtLeast(short + 3)}},
		"one unknown": {[]string{"demo-dev-search", ""}, map[string]offer.Length{"vector_bucket_name": offer.AtLeast(3), "vector_bucket_arn": offer.AtLeast(short + 3)}},
	} {
		if n, got := effects(t, tt.names, offer.Principal, offer.KeyValue); n != 1 || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %d, %+v, want %+v", name, n, got, tt.want)
		}
	}
}

func TestEdge(t *testing.T) {
	for _, tt := range []struct {
		profile, all, some string
		data               offer.Data
	}{
		{"search", "searches the indexes of", "searches some indexes of", offer.DataToConsumer},
		{"fill", "adds and removes vectors in the indexes of", "adds and removes vectors in some indexes of", offer.DataToTarget},
		{"make-indexes", "makes indexes in", "makes some indexes in", offer.DataToTarget},
		{"delete-indexes", "deletes the indexes of", "deletes some indexes of", offer.DataToTarget},
		{"list-indexes", "lists the indexes of", "", offer.DataToConsumer},
	} {
		for index, want := range map[string]string{"": tt.all, "notes-*": tt.some} {
			if want == "" {
				continue
			}
			settings := map[string]any{"profile": tt.profile}
			if index != "" {
				settings["index"] = index
			}
			if e := New().Edge(nil, settings); e.Description != want || e.Data != tt.data || e.Type != tt.profile || e.Valid() != nil {
				t.Errorf("%+v, want %s", e, want)
			}
		}
	}
}

func TestNameNeeds(t *testing.T) {
	got, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	n := got[0]
	if n.Input != "name" || n.Label != "vector bucket" || n.Namespace != "aws/vector-bucket/123456789012/ap-southeast-2" || n.Suffix != "" ||
		n.Shape.Global || n.Shape.MinLength != 3 || n.Shape.MaxLength != 63 || n.Shape.Valid() != nil {
		t.Errorf("%+v", n)
	}
}
