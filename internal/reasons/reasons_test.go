package reasons

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	for text, want := range map[string]int{
		"Only made-up data is here": 0,
		strings.Repeat("a", Max):    0,
		"<team> owns <alerts>":      0, // not one pair of brackets round all of it
		"x":                         1,
		"        x        ":         1,
		strings.Repeat("a", Max+1):  1,
		"<say why this is right>":   1,
		"<why>":                     2, // too short as well
		"":                          1,
	} {
		if got := Check(text); len(got) != want {
			t.Errorf("Check(%q) = %v, want %d problems", text, got, want)
		}
	}
}

func TestHidden(t *testing.T) {
	for text, want := range map[string]bool{
		"Only made-up data, for Māori too": false,
		"two\nlines":                       true,
		"a\u202eb":                         true,
		"a\xffb":                           true,
	} {
		if Hidden(text) != want {
			t.Errorf("Hidden(%q) = %v", text, !want)
		}
	}
}
