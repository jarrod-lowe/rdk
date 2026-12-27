package testkit

import (
	"regexp"
	"strconv"
	"testing"
)

// Each test runs in exactly one part, also one that no list names.
func TestEachTestIsInOnePart(t *testing.T) {
	elsewhere := map[int][]string{2: {"TestA", "TestB"}, 3: {"TestC"}}
	for test, want := range map[string]int{"TestA": 2, "TestB": 2, "TestC": 3, "TestAB": 1, "TestNew": 1} {
		for part := 1; part <= Parts; part++ {
			run, skip, err := selection(strconv.Itoa(part), 1, elsewhere)
			if err != nil {
				t.Fatal(err)
			}
			runs := run != nothing && regexp.MustCompile(run).MatchString(test) &&
				(skip == "" || !regexp.MustCompile(skip).MatchString(test))
			if runs != (part == want) {
				t.Errorf("%s in part %d: %v, and its part is %d", test, part, runs, want)
			}
		}
	}
}

func TestAPartThatIsNotThereIsAnError(t *testing.T) {
	for _, part := range []string{"0", strconv.Itoa(Parts + 1), "x", "1/4"} {
		if _, _, err := selection(part, 1, nil); err == nil {
			t.Errorf("part %q was accepted", part)
		}
	}
}
