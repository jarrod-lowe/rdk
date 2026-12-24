package deployment

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func acct(file string, accounts map[string]string) File {
	return File{File: file, Accounts: accounts, Environments: map[string]Environment{}}
}

func TestCheckAcrossAllowsSeveralNamesOneNumberInOneFile(t *testing.T) {
	f := acct("rdk/deployments/github.com/a/a.yaml", map[string]string{"dev": "111111111111", "stage": "111111111111"})
	if got := CheckAcross([]File{f}); len(got) != 0 {
		t.Errorf("diagnostics = %v", codes(got))
	}
}

func TestCheckAcrossAllowsDistinctNumbers(t *testing.T) {
	a := acct("rdk/deployments/github.com/a/a.yaml", map[string]string{"dev": "111111111111"})
	b := acct("rdk/deployments/github.com/b/b.yaml", map[string]string{"dev": "111111111112"})
	if got := CheckAcross([]File{a, b}); len(got) != 0 {
		t.Errorf("diagnostics = %v", codes(got))
	}
}

func TestCheckAcrossReportsTheLaterFileNamingTheFirst(t *testing.T) {
	a := acct("rdk/deployments/github.com/a/a.yaml", map[string]string{"dev": "111111111111"})
	b := acct("rdk/deployments/github.com/b/b.yaml", map[string]string{"sandbox": "111111111111", "other": "111111111112"})
	got := CheckAcross([]File{a, b})
	if len(got) != 1 {
		t.Fatalf("diagnostics = %v", codes(got))
	}
	d := got[0]
	if d.Code != diag.CodeDeploymentAccountShared || d.File != b.File || d.Field != "aws.accounts.sandbox" {
		t.Errorf("got %s %s %s", d.Code, d.File, d.Field)
	}
	for _, want := range []string{"111111111111", a.File, `"dev"`, `"sandbox"`, "collide", "instance name"} {
		if !strings.Contains(d.Summary+" "+d.Hint, want) {
			t.Errorf("message lacks %q: %s / %s", want, d.Summary, d.Hint)
		}
	}
	if d.Hint == "" {
		t.Error("no hint")
	}
}

// A file with two names on a shared number is one clash, not two.
func TestCheckAcrossReportsEachClashingFileOncePerNumber(t *testing.T) {
	a := acct("rdk/deployments/github.com/a/a.yaml", map[string]string{"dev": "111111111111"})
	b := acct("rdk/deployments/github.com/b/b.yaml", map[string]string{"x": "111111111111", "y": "111111111111"})
	got := CheckAcross([]File{a, b})
	if want := []string{diag.CodeDeploymentAccountShared + " aws.accounts.x"}; !reflect.DeepEqual(codes(got), want) {
		t.Errorf("got %v, want %v", codes(got), want)
	}
}

func TestCheckAcrossThreeFilesNameTheFirst(t *testing.T) {
	a := acct("rdk/deployments/github.com/a/a.yaml", map[string]string{"dev": "111111111111"})
	b := acct("rdk/deployments/github.com/b/b.yaml", map[string]string{"dev": "111111111111"})
	c := acct("rdk/deployments/github.com/c/c.yaml", map[string]string{"dev": "111111111111"})
	got := CheckAcross([]File{a, b, c})
	if len(got) != 2 || got[0].File != b.File || got[1].File != c.File {
		t.Fatalf("diagnostics = %v", codes(got))
	}
	for _, d := range got {
		if !strings.Contains(d.Summary, a.File) {
			t.Errorf("%s does not name the first file: %s", d.File, d.Summary)
		}
	}
}

func TestCheckAcrossIsIndependentOfInputOrder(t *testing.T) {
	a := acct("rdk/deployments/github.com/a/a.yaml", map[string]string{"dev": "111111111111"})
	b := acct("rdk/deployments/github.com/b/b.yaml", map[string]string{"dev": "111111111111", "z": "111111111113"})
	c := acct("rdk/deployments/github.com/c/c.yaml", map[string]string{"dev": "111111111111", "z": "111111111113"})
	want := CheckAcross([]File{a, b, c})
	for _, in := range [][]File{{c, b, a}, {b, c, a}, {c, a, b}} {
		if got := CheckAcross(in); !reflect.DeepEqual(got, want) {
			t.Errorf("order dependent: %v vs %v", codes(got), codes(want))
		}
	}
	if len(want) != 3 {
		t.Errorf("diagnostics = %v", codes(want))
	}
}

func TestCheckAcrossDoesNotReorderItsInput(t *testing.T) {
	a := acct("rdk/deployments/github.com/b/b.yaml", map[string]string{"dev": "1"})
	b := acct("rdk/deployments/github.com/a/a.yaml", map[string]string{"dev": "1"})
	in := []File{a, b}
	CheckAcross(in)
	if in[0].File != a.File {
		t.Error("input reordered")
	}
}
