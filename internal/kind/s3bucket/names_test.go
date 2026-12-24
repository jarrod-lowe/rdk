package s3bucket

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

var sydney = naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"}

// account_local: false is the global name exactly as it was before the option
// existed: this asserts every part of the need.
func TestNameNeedsGlobal(t *testing.T) {
	got, err := New().NameNeeds(map[string]any{"account_local": false}, sydney)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("needs = %+v", got)
	}
	n := got[0]
	if n.Suffix != "" || n.LengthHint != "" || n.Qualifier != "" {
		t.Errorf("a global name has a suffix, hint or qualifier: %+v", n)
	}
	if n.Input != "name" || n.Label != "bucket" || n.Namespace != "aws/s3-bucket" {
		t.Errorf("need = %+v", n)
	}
	s := n.Shape
	if s.Style != naming.Flat || !s.Global || s.MinLength != 3 || s.MaxLength != 63 {
		t.Errorf("shape = %+v", s)
	}
	if err := s.Valid(); err != nil {
		t.Error(err)
	}
	var prefixes, suffixes []string
	for _, a := range s.Forbidden {
		if a.Prefix {
			prefixes = append(prefixes, a.Text)
		} else {
			suffixes = append(suffixes, a.Text)
		}
	}
	for _, w := range []string{"xn--", "sthree-", "amzn-s3-demo-"} {
		if !has(prefixes, w) {
			t.Errorf("prefix %q is not forbidden", w)
		}
	}
	for _, w := range []string{"-s3alias", "--ol-s3", "--x-s3", "--table-s3", "-an"} {
		if !has(suffixes, w) {
			t.Errorf("suffix %q is not forbidden", w)
		}
	}
}

// By default the name is in S3's account regional namespace: S3's suffix, a
// namespace of its own for each account and region, and every reserved affix
// but the "-an" that the suffix itself ends with.
func TestNameNeedsAccountLocalIsTheDefault(t *testing.T) {
	for name, attrs := range map[string]map[string]any{"absent": nil, "true": {"account_local": true}} {
		got, err := New().NameNeeds(attrs, sydney)
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
		n := got[0]
		if n.Input != "name" || n.Label != "bucket" || n.Suffix != "-{account}-{region}-an" || n.Namespace != "aws/s3-bucket/123456789012/ap-southeast-2" {
			t.Errorf("%s: need = %+v", name, n)
		}
		if !strings.Contains(n.LengthHint, "account_local: false") {
			t.Errorf("%s: length hint = %q", name, n.LengthHint)
		}
		s := n.Shape
		if s.Style != naming.Flat || s.Global || s.MinLength != 3 || s.MaxLength != 63 {
			t.Errorf("%s: shape = %+v", name, s)
		}
		if len(s.Forbidden) != len(reservedAffixes)-1 || slices.Contains(s.Forbidden, naming.Affix{Text: "-an"}) {
			t.Errorf("%s: forbidden = %+v", name, s.Forbidden)
		}
		if p := n.PolicyShape(); p.MaxLength != 32 {
			t.Errorf("%s: the policy may use %d characters, want 32", name, p.MaxLength)
		}
	}
}

func TestAccountLocalThatIsNotABoolIsAnError(t *testing.T) {
	attrs := map[string]any{"account_local": "false"}
	if _, err := New().NameNeeds(attrs, sydney); err == nil {
		t.Error("NameNeeds accepted a string")
	}
	if _, err := New().ModuleCall(attrs); err == nil {
		t.Error("ModuleCall accepted a string")
	}
}

// The shape must not share its Forbidden slice between calls.
func TestNameNeedsDoNotShareTheForbiddenList(t *testing.T) {
	for _, local := range []bool{true, false} {
		attrs := map[string]any{"account_local": local}
		a, _ := New().NameNeeds(attrs, sydney)
		a[0].Shape.Forbidden[0].Text = "changed"
		b, _ := New().NameNeeds(attrs, sydney)
		if b[0].Shape.Forbidden[0].Text != "xn--" {
			t.Fatal("a caller changed the kind's list")
		}
	}
}

func has(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// The root module wires the name inputs without an environment, so NameInputs
// must agree with what NameNeeds asks for in any environment.
func TestNameInputsMatchNameNeeds(t *testing.T) {
	for _, local := range []bool{true, false} {
		needs, err := New().NameNeeds(map[string]any{"account_local": local}, sydney)
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for _, n := range needs {
			want = append(want, n.Input)
		}
		slices.Sort(want)
		if got := New().NameInputs(); !slices.Equal(got, want) {
			t.Fatalf("account_local %v: NameInputs = %v, NameNeeds fills %v", local, got, want)
		}
	}
}
