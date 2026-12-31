package testkit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Each test runs in exactly one part: a listed one in its own, and any other in one of the
// parts that share the rest.
func TestEachTestIsInOnePart(t *testing.T) {
	listed := map[int][]string{2: {"TestA", "TestB"}, 4: {"TestC"}}
	there := []string{"TestA", "TestB", "TestC", "TestAB", "TestNew", "ExampleX"}
	ran := map[string][]int{}
	for part := 1; part <= Parts; part++ {
		tests, err := selection(strconv.Itoa(part), there, []int{1, 2, 3}, listed)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range tests {
			ran[name] = append(ran[name], part)
		}
	}
	for _, name := range there {
		if len(ran[name]) != 1 {
			t.Errorf("%s runs in the parts %v, want one", name, ran[name])
		}
	}
	for name, want := range map[string]int{"TestA": 2, "TestB": 2, "TestC": 4} {
		if !slices.Equal(ran[name], []int{want}) {
			t.Errorf("%s runs in %v, want %d", name, ran[name], want)
		}
	}
	for _, name := range []string{"TestAB", "TestNew", "ExampleX"} {
		if slices.Contains(ran[name], 4) {
			t.Errorf("%s runs in part 4, which does not share the rest", name)
		}
	}
}

// New tests do not all land in the same part.
func TestTheRestIsSpread(t *testing.T) {
	var there []string
	for i := range 300 {
		there = append(there, fmt.Sprintf("TestNumber%d", i))
	}
	for _, part := range []string{"1", "2", "3"} {
		tests, err := selection(part, there, []int{1, 2, 3}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(tests) < 60 {
			t.Errorf("part %s has %d of 300 tests", part, len(tests))
		}
	}
}

// A mistake in the division stops the run in every part, as otherwise a test could run nowhere.
func TestAWrongDivisionIsAnError(t *testing.T) {
	there := []string{"TestA", "TestB"}
	for name, c := range map[string]struct {
		part   string
		rest   []int
		listed map[int][]string
		want   string
	}{
		"part 0":                          {"0", []int{1}, nil, "not a number from 1 to"},
		"a part too many":                 {strconv.Itoa(Parts + 1), []int{1}, nil, "not a number from 1 to"},
		"no number":                       {"x", []int{1}, nil, "not a number from 1 to"},
		"a fraction":                      {"1/4", []int{1}, nil, "not a number from 1 to"},
		"no part for the rest":            {"1", nil, nil, "no part"},
		"the rest where CI runs none":     {"1", []int{1, Parts + 1}, nil, fmt.Sprintf("there is no part %d", Parts+1)},
		"a list where CI runs none":       {"1", []int{1}, map[int][]string{0: {"TestA"}}, "there is no part 0"},
		"the rest twice in one part":      {"1", []int{1, 1}, nil, "twice"},
		"a test in two lists":             {"1", []int{1}, map[int][]string{2: {"TestA"}, 3: {"TestA"}}, "TestA is listed twice"},
		"a listed test that is not there": {"1", []int{1}, map[int][]string{2: {"TestGone"}}, "there is no test TestGone"},
	} {
		if _, err := selection(c.part, there, c.rest, c.listed); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
