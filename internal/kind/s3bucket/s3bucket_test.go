package s3bucket

import (
	"io/fs"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/offer"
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
	want := []string{"main.tf", "outputs.tf", "variables.tf"}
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
	if len(o.Settings) != 1 {
		t.Fatalf("settings = %+v, want exactly profile", o.Settings)
	}
	f := o.Settings[0]
	if f.Name != "profile" || f.Type != schema.StringType || f.Required {
		t.Errorf("profile field = %+v", f)
	}
	if want := []string{"read-only", "write-only", "read-write"}; !slices.Equal(f.Choices, want) {
		t.Errorf("Choices = %v, want %v", f.Choices, want)
	}
	if f.Default != "read-write" {
		t.Errorf("Default = %v, want read-write", f.Default)
	}
}

type wantPolicy struct {
	actions   []string
	resources []offer.Value
}

var (
	objects = wantPolicy{
		[]string{"s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"},
		[]offer.Value{offer.RefTo("arn", "/*")},
	}
	readObjects = wantPolicy{[]string{"s3:GetObject"}, []offer.Value{offer.RefTo("arn", "/*")}}
	list        = wantPolicy{[]string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")}}
)

func TestEffectsPerProfile(t *testing.T) {
	both := []offer.Capability{offer.Principal, offer.KeyValue}
	onlyPrincipal := []offer.Capability{offer.Principal}
	cases := []struct {
		profile  string
		policies []wantPolicy
	}{
		{"read-only", []wantPolicy{readObjects, list}},
		{"write-only", []wantPolicy{objects}},
		{"read-write", []wantPolicy{
			{[]string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"}, []offer.Value{offer.RefTo("arn", "/*")}},
			list,
		}},
	}
	for _, tc := range cases {
		for _, caps := range [][]offer.Capability{both, onlyPrincipal} {
			name := tc.profile + "/" + strings.Join(capNames(caps), "+")
			t.Run(name, func(t *testing.T) {
				effects, err := New().Effects("photo-store", map[string]any{"name": "photo-store"}, map[string]any{"profile": tc.profile}, []string{"photo-store"}, caps)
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
						policies = append(policies, wantPolicy{p.Actions, p.Resources})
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
					{Key: "PHOTO_STORE_BUCKET_NAME", Value: offer.RefTo("name", ""), ValueLength: offer.Exactly(11)},         // len("photo-store")
					{Key: "PHOTO_STORE_BUCKET_ARN", Value: offer.RefTo("arn", ""), ValueLength: offer.Between(13+11, 20+11)}, // "arn:aws:s3:::" to "arn:aws-us-gov:s3:::", plus the name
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
		"PHOTOS_BUCKET_NAME": offer.Between(28, 30),
		"PHOTOS_BUCKET_ARN":  offer.Between(13+28, 20+30),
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
		"PHOTOS_BUCKET_NAME": offer.AtLeast(3),
		"PHOTOS_BUCKET_ARN":  offer.AtLeast(13 + 3),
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
		"PHOTOS_BUCKET_NAME": offer.AtLeast(3),
		"PHOTOS_BUCKET_ARN":  offer.AtLeast(13 + 3),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lengths = %+v, want %+v", got, want)
	}
}
