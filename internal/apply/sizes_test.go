package apply

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestApplyRefusesASizeAndWritesNothing(t *testing.T) {
	m := movesRepo(t)
	before := snapshot(m)
	m.Files()["rdk/sizes.yaml"] = []byte("kind: policy\nname: sizes\ndescription: d\nsizes:\n  lambda:\n    large: { memory_mb: { prod: 512 } }\n")
	_, err := applyMoves(m, false)
	wantCodes(t, err, diag.CodeSizeIncomplete)
	for p, was := range before {
		if string(m.Files()[p]) != was {
			t.Errorf("a refused apply changed %s", p)
		}
	}
	// A value has the rules of the setting itself.
	edit(t, m, "rdk/sizes.yaml", "{ prod: 512 }", "{ default: 384, prod: 64 }")
	_, err = applyMoves(m, false)
	wantCodes(t, err, diag.CodeIntOutOfRange)
	edit(t, m, "rdk/sizes.yaml", "prod: 64", "prod: 512")
	if _, err := applyMoves(m, false); err != nil {
		t.Fatal(err)
	}
	// Nothing asks for the size, so nothing that is generated has it.
	for p, text := range m.Files() {
		if strings.HasPrefix(p, "rdk-managed/") && strings.HasSuffix(p, ".json") && strings.Contains(string(text), `"settings"`) {
			t.Errorf("%s has settings", p)
		}
	}
}
