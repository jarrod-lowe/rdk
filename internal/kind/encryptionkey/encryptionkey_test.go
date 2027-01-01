package encryptionkey

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
)

func TestModuleCall(t *testing.T) {
	for name, tc := range map[string]struct{ attrs, want map[string]any }{
		"nothing more":   {map[string]any{}, map[string]any{"description": "d"}},
		"not protected":  {map[string]any{"deletion_protection": false}, map[string]any{"description": "d", "deletion_protection": false}},
		"what rdk gives": {map[string]any{"rotation_policy": "yearly", AllowedField: []string{"a"}}, map[string]any{"description": "d"}},
	} {
		tc.attrs["name"], tc.attrs["description"] = "ours", "d"
		if got, err := New().ModuleCall(tc.attrs); err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

// rdk's own values are in the module and in the schema, which rdk explain and the README go by. They must be the same.
func TestTheModuleHasRdksOwnValues(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	f, _ := New().Schema().Field(rotationField)
	e := f.Entry[0]
	if want := fmt.Sprintf(`%s = optional(string, "%v")`, e.Name, e.RdkDefault); !strings.Contains(string(b), want) {
		t.Errorf("the module does not have %s", want)
	}
	if e.RdkDefault != 365 || *e.Min != 90 || *e.Max != 2560 || !reflect.DeepEqual(e.Words, []string{"never"}) {
		t.Errorf("%+v", e)
	}
	_, block, _ := strings.Cut(string(b), `variable "deletion_protection" {`)
	block, _, _ = strings.Cut(block, "\n}")
	if f, _ = New().Schema().Field(protectionField); f.RdkDefault != true || !regexp.MustCompile(`default +=\strue\n`).MatchString(block) {
		t.Error("a key is not protected by default, in the module or in the schema")
	}
}

func TestNameNeeds(t *testing.T) {
	needs, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	want := []naming.Need{{Input: "name", Label: "key alias", Namespace: "aws/kms-alias/123456789012/ap-southeast-2",
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 250}}}
	if err != nil || !reflect.DeepEqual(needs, want) || !reflect.DeepEqual(New().NameInputs(), []string{"name"}) {
		t.Errorf("%+v, %v", needs, err)
	}
	if _, err := New().NameNeeds(nil, naming.Environment{Name: "dev"}); err == nil {
		t.Error("want an error for an environment with no account (an rdk bug, not a user error)")
	}
}

func TestClassification(t *testing.T) {
	given := []string{"protected", "health"}
	if got := Classification(map[string]any{AllowedField: given}, "x"); got != "health+protected" || given[0] != "protected" {
		t.Errorf("%s, and the definition has %v", got, given)
	}
	if got := Classification(nil, "x"); got != "x" {
		t.Error(got)
	}
}

// A store's leave to use its key is for that key, and only through the store's own service.
func TestUse(t *testing.T) {
	if Use(nil, "s3", Decrypt) != nil || Pair(nil) != nil || References(nil) != nil || len(Inputs(nil)) != 0 || UseToRead(nil, "s3", Decrypt) != nil || PairsToRead(nil) != nil || CheckOld(nil) != nil {
		t.Error("a store with no key has something of one")
	}
	attrs := map[string]any{"encryption_key": "ours"}
	r, err := offer.PolicyWith(Use(attrs, "s3", Decrypt)[0]).Render(func(output, _ string) string { return "${module.files." + output + "}" })
	if err != nil {
		t.Fatal(err)
	}
	p, _ := r.Policy()
	if c := p.Condition; len(c) != 1 || c[0].Name != "StringLike" || len(c[0].Keys) != 1 || c[0].Keys[0].Name != "kms:ViaService" || !reflect.DeepEqual(c[0].Keys[0].Values, []string{"s3.*.amazonaws.com"}) {
		t.Errorf("%+v", p)
	}
	if arn, ok := KeyIn(p); !ok || arn != "${module.files.encryption_key_arn}" || !reflect.DeepEqual(p.Actions, []string{"kms:Decrypt"}) {
		t.Errorf("%+v", p)
	}
	p.Actions = []string{"kms:Decrypt", "sqs:SendMessage"}
	if _, ok := KeyIn(p); ok {
		t.Error("leave for something else is taken for that of a key")
	}
	if got := BusInputs(attrs); !reflect.DeepEqual(got, map[string]any{"encryption_key": map[string]any{"arn": "${module.ours.arn_with_policy}"}}) {
		t.Errorf("%v", got)
	}
}
