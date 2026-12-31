package main

import (
	"os"
	"strings"
	"testing"
)

// bootstrap.sh and the pipeline ask the internet about a zone in the same words, or one could say that a
// zone is connected and the other not.
func TestBothScriptsAskTheInternetAlike(t *testing.T) {
	t.Parallel()
	function := func(path, name string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, after, found := strings.Cut(string(b), "\n"+name+"() {\n")
		body, _, ended := strings.Cut(after, "\n}\n")
		if !found || !ended {
			t.Fatalf("%s has no %s", path, name)
		}
		return body
	}
	for _, name := range []string{"ask_dns", "ask_above"} {
		a := function("testdata/golden/managed-zone/want/bootstrap/workloads-dev/bootstrap.sh", name)
		if b := function("internal/pipeline/static/scripts/check-records.sh", name); a != b {
			t.Errorf("%s of bootstrap.sh is\n%s\nand of check-records.sh\n%s", name, a, b)
		}
	}
}
