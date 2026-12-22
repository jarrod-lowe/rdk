package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The workflow is a static skeleton: every golden case that has environments
// must hold the same bytes, and a case without any holds none.
func TestGoldenWorkflowIsIdenticalInEveryCase(t *testing.T) {
	cases, err := os.ReadDir("testdata/golden")
	if err != nil {
		t.Fatal(err)
	}
	var first []byte
	var firstCase string
	with := 0
	for _, c := range cases {
		b, err := os.ReadFile(filepath.Join("testdata", "golden", c.Name(), "want-outside", ".github", "workflows", "rdk.yml"))
		hasEnvs := false
		if _, err := os.Stat(filepath.Join("testdata", "golden", c.Name(), "want", "pipeline", "environments.json")); err == nil {
			hasEnvs = true
		}
		if os.IsNotExist(err) && !hasEnvs {
			continue
		}
		if err != nil {
			t.Errorf("%s has environments but no workflow: %v", c.Name(), err)
			continue
		}
		with++
		if first == nil {
			first, firstCase = b, c.Name()
		} else if string(b) != string(first) {
			t.Errorf("%s's workflow differs from %s's", c.Name(), firstCase)
		}
	}
	if with < 2 {
		t.Errorf("only %d golden cases have environments; the comparison proves nothing", with)
	}
}

// A case that has no environments writes no workflow and no pipeline.
func TestGoldenCasesWithoutEnvironmentsHaveNoPipeline(t *testing.T) {
	for _, name := range []string{"basic", "lambda"} {
		for _, p := range []string{"want-outside", "want/pipeline"} {
			if _, err := os.Stat(filepath.Join("testdata", "golden", name, p)); err == nil {
				t.Errorf("%s has %s", name, p)
			}
		}
	}
}
