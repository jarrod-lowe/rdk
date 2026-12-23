package lambda

import (
	"os"
	"regexp"
	"testing"
)

// The requirements apply reports and the pins the build enforces are one
// list; buildtool cannot import this package (it is copied into the user's
// repo), so a test holds the two together.
func TestGoRequiresMatchTheBuildToolsPins(t *testing.T) {
	b, err := os.ReadFile("buildtool/versions.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`\{"([^"]+)", "(v[^"]+)"\}`)
	var want [][2]string
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		want = append(want, [2]string{m[1], m[2]})
	}
	got := Kind{}.GoRequires()
	if len(got) == 0 || len(got) != len(want) {
		t.Fatalf("GoRequires = %v, buildtool pins = %v", got, want)
	}
	for i, r := range got {
		if r.Path != want[i][0] || r.Version != want[i][1] {
			t.Errorf("[%d] %v, want %v", i, r, want[i])
		}
	}
}
