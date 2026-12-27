package codecheck

import (
	"slices"
	"testing"
)

func TestUnionIsSortedAndHasEachNameOnce(t *testing.T) {
	got := Union([]Name{"b", "a"}, nil, []Name{"c", "a"})
	if want := []Name{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Errorf("Union = %v, want %v", got, want)
	}
	// Never nil: it becomes a JSON list that the workflow reads.
	if got := Union(); got == nil || len(got) != 0 {
		t.Errorf("Union() = %#v, want an empty list", got)
	}
}

func TestAllIsSortedAndACopy(t *testing.T) {
	all := All()
	if !slices.IsSorted(all) || len(slices.Compact(slices.Clone(all))) != len(all) {
		t.Errorf("All() = %v, want each name once, sorted", all)
	}
	all[0] = "changed"
	if All()[0] == "changed" {
		t.Error("All() gives out its own list")
	}
}
