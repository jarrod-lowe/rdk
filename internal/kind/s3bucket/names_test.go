package s3bucket

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

func TestNameNeeds(t *testing.T) {
	got, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("needs = %+v", got)
	}
	n := got[0]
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

// The shape must not share its Forbidden slice between calls.
func TestNameNeedsDoNotShareTheForbiddenList(t *testing.T) {
	a, _ := New().NameNeeds(nil, naming.Environment{})
	a[0].Shape.Forbidden[0].Text = "changed"
	b, _ := New().NameNeeds(nil, naming.Environment{})
	if b[0].Shape.Forbidden[0].Text != "xn--" {
		t.Fatal("a caller changed the kind's list")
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
