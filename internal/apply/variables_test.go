package apply

import (
	"errors"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func TestApplyRefusesAVariableWithNoValueAndWritesNothing(t *testing.T) {
	m := movesRepo(t)
	m.Files()["go.mod"] = []byte(goModText)
	before := snapshot(m)
	const function = "kind: lambda\nname: list-notes\ndescription: d\ninput: { type: In }\noutput: { type: Out }\n"
	m.Files()["rdk/list-notes.yaml"] = []byte(function + "variables: { PAGE_SIZE: { prod: 200 } }\n")
	_, err := applyMoves(m, false)
	wantCodes(t, err, diag.CodeEnvironmentValueMissing)
	var de *diag.Error
	if !errors.As(err, &de) || de.Field != "variables.PAGE_SIZE" {
		t.Errorf("err = %+v", err)
	}
	for p, was := range before {
		if string(m.Files()[p]) != was {
			t.Errorf("a refused apply changed %s", p)
		}
	}
	edit(t, m, "rdk/list-notes.yaml", "prod: 200", "default: 50, prod: 200")
	if _, err := applyMoves(m, false); err != nil {
		t.Fatal(err)
	}
}
