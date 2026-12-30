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

// The kind checks what an origin looks like, and only with the environments can rdk tell that a
// list with localhost reaches production.
func TestApplyRefusesAWebPageThatIsWrong(t *testing.T) {
	const bucket = "kind: s3-bucket\nname: attachments\ndescription: d\ncors_origins: "
	for name, tt := range map[string]struct{ value, field string }{
		"a slash at the end": {"[https://app.example.com/]", "cors_origins[0]"},
		"localhost for prod": {"{ dev: [], prod: [\"http://localhost:5173\"] }", "cors_origins.prod[0]"},
		"localhost for all":  {"[\"http://localhost:5173\"]", "cors_origins[0]"},
	} {
		m := movesRepo(t)
		m.Files()["rdk/attachments.yaml"] = []byte(bucket + tt.value + "\n")
		_, err := applyMoves(m, false)
		wantCodes(t, err, diag.CodeCORSOrigin)
		var de *diag.Error
		if !errors.As(err, &de) || de.Field != tt.field || de.Hint == "" {
			t.Errorf("%s: %+v", name, err)
		}
		m.Files()["rdk/attachments.yaml"] = []byte(bucket + "{ default: [\"http://localhost:5173\"], prod: [https://app.example.com] }\n")
		if _, err := applyMoves(m, false); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
