package s3bucket

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/cors"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func TestName(t *testing.T) {
	if got := New().Name(); got != "s3-bucket" {
		t.Errorf("Name() = %q, want s3-bucket", got)
	}
}

func TestSchemaFieldsRequiredAndDocumented(t *testing.T) {
	s := New().Schema()
	for _, want := range []string{"name", "description"} {
		f, ok := s.Field(want)
		if !ok {
			t.Fatalf("Schema missing field %q", want)
		}
		if !f.Required {
			t.Errorf("field %q: want required", want)
		}
		if f.Description == "" {
			t.Errorf("field %q: empty description (DD-13)", want)
		}
	}
}

func TestModuleCallIsIdentityAndCopies(t *testing.T) {
	attrs := map[string]any{"name": "assets", "description": "Static assets", "account_local": false}
	inputs, err := New().ModuleCall(attrs)
	if err != nil {
		t.Fatal(err)
	}
	// Identity, except name: the root module fills that from the naming policy.
	if _, has := inputs["name"]; has || inputs["description"] != "Static assets" || inputs["account_local"] != false || len(inputs) != 2 {
		t.Errorf("inputs = %v, want the attrs without name", inputs)
	}
	// Must be a fresh map, never an alias of the caller's attrs.
	inputs["description"] = "mutated"
	if attrs["description"] != "Static assets" {
		t.Error("ModuleCall aliased the caller's attrs map")
	}
}

// What a policy's entries say comes from internal/settings, and not from their names. The
// module has what nobody says, so a project that says nothing new has nothing new.
func TestModuleCallLeavesOutTheNamesOfEntries(t *testing.T) {
	inputs, err := New().ModuleCall(map[string]any{"name": "a", "versions": false, "retention_policy": "keep", "storage_policy": "archive", "lock_policy": "safe",
		"folders": map[string]any{"a": map[string]any{"retention_policy": "week"}}})
	if want := map[string]any{"account_local": true, "versions": false}; err != nil || !reflect.DeepEqual(inputs, want) {
		t.Errorf("%v, %v", inputs, err)
	}
}

// rdk's own values are in the module and in the schema, which rdk explain and the README
// go by. They must be the same.
func TestTheModuleHasRdksOwnValues(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, name := range []string{"retention", "storage", "lock"} {
		f, _ := New().Schema().Field(schema.PolicyField(name))
		_, block, _ := strings.Cut(text, `variable "`+name+`" {`)
		block, _, _ = strings.Cut(block, "\n}")
		if n := strings.Count(block, "optional("); n != len(f.Entry) {
			t.Errorf("%s: the module takes %d settings, and an entry has %d", name, n, len(f.Entry))
		}
		for _, e := range f.Entry {
			want := `string, "` + fmt.Sprint(e.RdkDefault) + `"`
			if e.RdkDefault == nil {
				want = "number"
			}
			if !regexp.MustCompile(e.Name + ` *= optional\(` + want + `\)`).MatchString(block) {
				t.Errorf("%s: %s is not %v in the module", name, e.Name, e.RdkDefault)
			}
		}
	}
	f, _ := New().Schema().Field("versions")
	_, block, _ := strings.Cut(text, `variable "versions" {`)
	if block, _, _ = strings.Cut(block, "\n}"); !regexp.MustCompile(`default +=\s` + fmt.Sprint(f.OwnDefault)).MatchString(block) {
		t.Errorf("versions is not %v in the module", f.OwnDefault)
	}
}

// Browsers remember for as long as everywhere else in rdk, and the setting waits until the apply
// role may change the bucket.
func TestTheModulesWebPages(t *testing.T) {
	b, _ := fs.ReadFile(New().ModuleFS(), "main.tf")
	_, block, _ := strings.Cut(string(b), `resource "aws_s3_bucket_cors_configuration" "this" {`)
	block, _, _ = strings.Cut(block, "\n}")
	for _, want := range []string{fmt.Sprintf(`max_age_seconds = %d `, cors.MaxAgeSeconds), "depends_on = [aws_s3_bucket_abac.this]"} {
		if !strings.Contains(block, want) {
			t.Errorf("the module has no %s", want)
		}
	}
}

func TestModuleCallHasTheWebPages(t *testing.T) {
	for _, v := range []any{[]string{"https://app.example.com"}, []string{}, "${a reference}"} {
		inputs, err := New().ModuleCall(map[string]any{"name": "a", "cors_origins": v})
		if want := map[string]any{"account_local": true, "cors_origins": v}; err != nil || !reflect.DeepEqual(inputs, want) {
			t.Errorf("%v, %v", inputs, err)
		}
	}
	if inputs, err := New().ModuleCall(map[string]any{"name": "a", "cors_origins": schema.ByType{"default": []string{}}}); err == nil {
		t.Errorf("rdk has not chosen a type of environment, and the module gets %v", inputs)
	}
}

// Every choice in the schema has a storage class in the module.
func TestTheModuleHasEveryStorageClass(t *testing.T) {
	b, _ := fs.ReadFile(New().ModuleFS(), "main.tf")
	f, _ := New().Schema().Field("storage_policy")
	for _, c := range f.Entry[0].Choices {
		if !regexp.MustCompile(`(?m)^    ` + c + ` += "`).Match(b) {
			t.Errorf("no %s", c)
		}
	}
}

// A folder is text in a lifecycle rule and in an IAM policy, where * and $ are not.
func TestAFolderIsPlainText(t *testing.T) {
	folders, _ := New().Schema().Field("folders")
	pattern := regexp.MustCompile(folders.KeyPattern)
	for _, ok := range []string{"mail", "a", "a.b", ".hidden", "mail/raw", "mail/raw/2026", "...", "a..b", "..a", "Sent Mail", "it's (new)", "a@b.example", "x=1/y=2"} {
		if !pattern.MatchString(ok) {
			t.Errorf("%q is refused", ok)
		}
	}
	for _, bad := range []string{"", "/", "/mail", "mail/", "a//b", ".", "..", "a/..", "../a", "a/./b", "mail*", "ma?l", "$mail", "${aws:username}", "a\\b", "a\nb", "a\n", "mēra", "a%b", "a{b}", "a#b", "a\"b"} {
		if pattern.MatchString(bad) {
			t.Errorf("%q is taken", bad)
		}
	}
	long := func(n int) map[string]any {
		return map[string]any{"folders": map[string]any{strings.Repeat("a", n): map[string]any{}}}
	}
	if fe := validate(long(200)); fe != nil {
		t.Errorf("%+v", fe)
	}
	if fe := validate(long(201)); fe == nil || fe.Code != diag.CodeStringTooLong {
		t.Errorf("%+v", fe)
	}
}

// The option is always passed, so the module and NameNeeds agree on the
// default even for a caller that skipped parse.
func TestModuleCallDefaultsAccountLocal(t *testing.T) {
	inputs, err := New().ModuleCall(map[string]any{"name": "assets"})
	if err != nil || inputs["account_local"] != true {
		t.Errorf("inputs = %v, %v; want account_local true", inputs, err)
	}
}

func TestAccountLocalField(t *testing.T) {
	f, ok := New().Schema().Field("account_local")
	if !ok {
		t.Fatal("no account_local field")
	}
	if f.Type != schema.BoolType || f.Required || f.Default != true {
		t.Errorf("field = %+v, want an optional bool, default true", f)
	}
	// What an author must know before changing it on a deployed bucket.
	for _, w := range []string{"replaces the bucket", "old versions", "the apply fails", "Default true"} {
		if !strings.Contains(f.Description, w) {
			t.Errorf("description lacks %q", w)
		}
	}
}

// Replacing or removing a bucket that holds objects must fail the apply:
// force_destroy would make Terraform delete the objects first. The module must
// neither set it nor take an input that could.
func TestTheModuleNeverForceDestroys(t *testing.T) {
	fsys := New().ModuleFS()
	files, err := fs.Glob(fsys, "*.tf")
	if err != nil || len(files) == 0 {
		t.Fatalf("module files = %v, %v", files, err)
	}
	for _, name := range files {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			code, _, _ := strings.Cut(line, "#")
			if strings.Contains(code, "force_destroy") {
				t.Errorf("%s:%d: %s", name, i+1, line)
			}
		}
	}
	if _, ok := New().Schema().Field("force_destroy"); ok {
		t.Error("the kind has a force_destroy field")
	}
}

func TestModuleFSHasExpectedFiles(t *testing.T) {
	var got []string
	err := fs.WalkDir(New().ModuleFS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			got = append(got, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	want := []string{"classification.tf", "main.tf", "outputs.tf", "variables.tf"}
	if len(got) != len(want) {
		t.Fatalf("module files = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("module files = %v, want %v", got, want)
			break
		}
	}
}

func TestOfferShape(t *testing.T) {
	o := New().Offer()
	if err := o.Validate(); err != nil {
		t.Fatalf("Offer invalid: %v", err)
	}
	if len(o.Requires) != 1 || o.Requires[0] != offer.Principal {
		t.Errorf("Requires = %v, want [principal]", o.Requires)
	}
	if !o.Several {
		t.Error("a consumer cannot have a profile for each of two folders")
	}
	if len(o.Settings) != 2 {
		t.Fatalf("settings = %+v, want exactly profile and folder", o.Settings)
	}
	f := o.Settings[0]
	if f.Name != "profile" || f.Type != schema.StringType || f.Required {
		t.Errorf("profile field = %+v", f)
	}
	if want := []string{"read-only", "add-only", "write-only", "read-write"}; !slices.Equal(f.Choices, want) {
		t.Errorf("Choices = %v, want %v", f.Choices, want)
	}
	if f.Default != "read-write" {
		t.Errorf("Default = %v, want read-write", f.Default)
	}
	// The same rule as for a folder with retention of its own.
	folders, _ := New().Schema().Field("folders")
	if f := o.Settings[1]; f.Name != "folder" || f.Type != schema.StringType || f.Required || f.Default != nil || f.Pattern != folders.KeyPattern || f.MaxLen != maxFolder {
		t.Errorf("folder field = %+v", f)
	}
}

type wantPolicy struct {
	actions   []string
	resources []offer.Value
	condition []perm.Operator
}

func when(operator, key, value string) []perm.Operator {
	return []perm.Operator{{Name: operator, Keys: []perm.Key{{Name: key, Values: []string{value}}}}}
}

var (
	objects = wantPolicy{
		[]string{"s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"},
		[]offer.Value{offer.RefTo("arn", "/*")}, nil,
	}
	readObjects = wantPolicy{[]string{"s3:GetObject"}, []offer.Value{offer.RefTo("arn", "/*")}, nil}
	list        = wantPolicy{[]string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")}, nil}
)

func TestEffectsPerProfile(t *testing.T) {
	both := []offer.Capability{offer.Principal, offer.KeyValue}
	onlyPrincipal := []offer.Capability{offer.Principal}
	add := func(resource string) []wantPolicy {
		on := []offer.Value{offer.RefTo("arn", resource)}
		return []wantPolicy{
			{[]string{"s3:PutObject"}, on, when("Null", "s3:if-none-match", "false")},
			{[]string{"s3:PutObject"}, on, when("Bool", "s3:ObjectCreationOperation", "false")},
			{[]string{"s3:AbortMultipartUpload"}, on, nil},
		}
	}
	cases := []struct {
		profile, folder string
		policies        []wantPolicy
	}{
		{"read-only", "", []wantPolicy{readObjects, list}},
		{"add-only", "", add("/*")},
		{"write-only", "", []wantPolicy{objects}},
		{"read-write", "", []wantPolicy{
			{[]string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"}, []offer.Value{offer.RefTo("arn", "/*")}, nil},
			list,
		}},
		{"read-only", "mail", []wantPolicy{
			{[]string{"s3:GetObject"}, []offer.Value{offer.RefTo("arn", "/mail/*")}, nil},
			{[]string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")}, when("StringLike", "s3:prefix", "mail/*")},
		}},
		{"add-only", "mail/raw", add("/mail/raw/*")},
		{"write-only", "mail", []wantPolicy{{objects.actions, []offer.Value{offer.RefTo("arn", "/mail/*")}, nil}}},
	}
	for _, tc := range cases {
		for _, caps := range [][]offer.Capability{both, onlyPrincipal} {
			name := tc.profile + "/" + tc.folder + "/" + strings.Join(capNames(caps), "+")
			t.Run(name, func(t *testing.T) {
				effects, err := New().Effects("photo-store", map[string]any{"name": "photo-store"}, map[string]any{"profile": tc.profile, "folder": tc.folder}, []string{"photo-store"}, caps)
				if err != nil {
					t.Fatal(err)
				}
				var policies []wantPolicy
				var pairs []offer.KeyValuePair
				for _, e := range effects {
					if err := e.Valid(); err != nil {
						t.Fatalf("invalid effect: %v", err)
					}
					if !offer.Has(caps, e.Needs()) {
						t.Errorf("effect needs %q, which the consumer lacks", e.Needs())
					}
					if p, ok := e.Policy(); ok {
						if p.Effect != "Allow" {
							t.Errorf("effect = %q, want Allow", p.Effect)
						}
						policies = append(policies, wantPolicy{p.Actions, p.Resources, p.Condition})
					}
					if kv, ok := e.Pair(); ok {
						pairs = append(pairs, kv)
					}
				}
				if !reflect.DeepEqual(policies, tc.policies) {
					t.Errorf("policies = %+v, want %+v", policies, tc.policies)
				}
				if !offer.Has(caps, offer.KeyValue) {
					if len(pairs) != 0 {
						t.Errorf("pairs = %+v for a consumer without key-value", pairs)
					}
					return
				}
				want := []offer.KeyValuePair{
					{Key: "bucket_name", Value: offer.RefTo("name", ""), ValueLength: offer.Exactly(11)},         // len("photo-store")
					{Key: "bucket_arn", Value: offer.RefTo("arn", ""), ValueLength: offer.Between(13+11, 20+11)}, // "arn:aws:s3:::" to "arn:aws-us-gov:s3:::", plus the name
				}
				if !reflect.DeepEqual(pairs, want) {
					t.Errorf("pairs = %+v, want %+v", pairs, want)
				}
			})
		}
	}
}

func capNames(caps []offer.Capability) []string {
	var out []string
	for _, c := range caps {
		out = append(out, string(c))
	}
	return out
}

// add-only must never allow what replaces or removes a file.
func TestAddOnlyAllowsNothingElse(t *testing.T) {
	statements, err := Statements("add-only", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range statements {
		for _, a := range s.Actions {
			if a != "s3:PutObject" && a != "s3:AbortMultipartUpload" || a == "s3:PutObject" && len(s.Condition) == 0 {
				t.Errorf("%+v", s)
			}
		}
	}
}

func TestEdgeSaysWhichFolder(t *testing.T) {
	for want, settings := range map[string]map[string]any{
		"adds objects to":                          {"profile": "add-only"},
		"adds objects to the folder mail/ of":      {"profile": "add-only", "folder": "mail"},
		"reads and writes objects in":              {"profile": "read-write"},
		"reads objects in the folder mail/raw/ of": {"profile": "read-only", "folder": "mail/raw"},
	} {
		if e := New().Edge(nil, settings); e.Description != want || e.Valid() != nil {
			t.Errorf("%+v, want %s", e, want)
		}
	}
}

func TestEffectsRejectsAnUnknownProfile(t *testing.T) {
	_, err := New().Effects("x", nil, map[string]any{"profile": "admin"}, nil, []offer.Capability{offer.Principal})
	if err == nil {
		t.Error("want an error for a profile outside the choices (an rdk bug, not a user error)")
	}
}

func pairsOf(t *testing.T, target string, names []string) map[string]offer.Length {
	t.Helper()
	effects, err := New().Effects(target, nil, map[string]any{"profile": "read-only"}, names, []offer.Capability{offer.Principal, offer.KeyValue})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]offer.Length{}
	for _, e := range effects {
		if kv, ok := e.Pair(); ok {
			out[kv.Key] = kv.ValueLength
		}
	}
	return out
}

// The value lengths come from the physical names the policy chose, one per
// environment: the shortest and longest bound the name, and the ARN adds the
// shortest and longest partition prefixes.
func TestEffectsLengthsSpanThePhysicalNames(t *testing.T) {
	got := pairsOf(t, "photos", []string{"demo-dev-photos-123456789012", "demo-stage-photos-123456789012"}) // 28 and 30
	want := map[string]offer.Length{
		"bucket_name": offer.Between(28, 30),
		"bucket_arn":  offer.Between(13+28, 20+30),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lengths = %+v, want %+v", got, want)
	}
}

// With no environment there is no physical name and the policy is opaque (it
// may abbreviate), so only the bucket shape's minimum is certain: a lower bound
// of 3 characters, which makes the consumer's size check warn instead of
// guessing.
func TestEffectsWithoutNamesOnlyKnowTheShapesMinimum(t *testing.T) {
	got := pairsOf(t, "photos", nil)
	want := map[string]offer.Length{
		"bucket_name": offer.AtLeast(3),
		"bucket_arn":  offer.AtLeast(13 + 3),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lengths = %+v, want %+v", got, want)
	}
}

// An empty name is an environment where naming failed: that name could be
// anything the shape allows, so the maximum is unknown and the minimum is the
// shape's, whatever the other environments chose.
func TestEffectsWithAnUnknownNameHaveNoMaximum(t *testing.T) {
	got := pairsOf(t, "photos", []string{"demo-dev-photos-123456789012", ""})
	want := map[string]offer.Length{
		"bucket_name": offer.AtLeast(3),
		"bucket_arn":  offer.AtLeast(13 + 3),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lengths = %+v, want %+v", got, want)
	}
}

// A CDN can only read, and everything, so there is nothing to say. The bucket's policy lets it in (served_by), and
// so the connection gives it nothing.
func TestTheOfferToACDN(t *testing.T) {
	all := New().Offers()
	if len(all) != 2 || !reflect.DeepEqual(all[1], New().Offer()) {
		t.Fatalf("%+v", all)
	}
	o := all[0]
	if err := o.Validate(); err != nil || len(o.Settings) != 0 || o.Several || !slices.Equal(o.Requires, []offer.Capability{offer.ServesFiles}) {
		t.Errorf("%+v, %v", o, err)
	}
	if got, err := New().Effects("files", nil, nil, []string{"acme-dev-files"}, []offer.Capability{offer.DomainName, offer.ServesFiles}); err != nil || len(got) != 0 {
		t.Errorf("%+v, %v", got, err)
	}
	if got := New().Edge(nil, map[string]any{}); got.Type != "serve" || got.Data != offer.DataToConsumer {
		t.Errorf("%+v", got)
	}
}
