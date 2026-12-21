package s3bucket

import (
	"io/fs"
	"reflect"
	"regexp"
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
	attrs := map[string]any{"name": "assets", "description": "Static assets"}
	inputs, err := New().ModuleCall(attrs)
	if err != nil {
		t.Fatal(err)
	}
	if inputs["name"] != "assets" || inputs["description"] != "Static assets" {
		t.Errorf("inputs = %v, want identity of attrs", inputs)
	}
	// Must be a fresh map, never an alias of the caller's attrs.
	inputs["name"] = "mutated"
	if attrs["name"] != "assets" {
		t.Error("ModuleCall aliased the caller's attrs map")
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
				effects, err := New().Effects("photo-store", map[string]any{"name": "photo-store"}, map[string]any{"profile": tc.profile}, caps)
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
					{Key: "PHOTO_STORE_BUCKET_NAME", Value: offer.RefTo("name", ""), MaxLen: 63},
					{Key: "PHOTO_STORE_BUCKET_ARN", Value: offer.RefTo("arn", ""), MaxLen: 76},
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
	_, err := New().Effects("x", nil, map[string]any{"profile": "admin"}, []offer.Capability{offer.Principal})
	if err == nil {
		t.Error("want an error for a profile outside the choices (an rdk bug, not a user error)")
	}
}

// Every output an offer refers to must exist in the module, or the generated
// Terraform references something undeclared.
func TestOfferedRefsExistInModuleOutputs(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "outputs.tf")
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^output\s+"([^"]+)"`).FindAllStringSubmatch(string(b), -1) {
		declared[m[1]] = true
	}
	for _, profile := range New().Offer().Settings[0].Choices {
		effects, err := New().Effects("x", nil, map[string]any{"profile": profile}, []offer.Capability{offer.Principal, offer.KeyValue})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range effects {
			var vals []offer.Value
			if p, ok := e.Policy(); ok {
				vals = p.Resources
			}
			if kv, ok := e.Pair(); ok {
				vals = append(vals, kv.Value)
			}
			for _, v := range vals {
				if out, _, ok := v.Ref(); ok && !declared[out] {
					t.Errorf("profile %s refers to output %q, not declared in outputs.tf (have %v)", profile, out, declared)
				}
			}
		}
	}
}
