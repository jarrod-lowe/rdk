package naming

import (
	"errors"
	"testing"
)

// A provider can refuse a word anywhere in a name. The error has the word, as only the
// caller knows which part of the name to change.
func TestAWordThatIsRefusedAnywhere(t *testing.T) {
	shape := NameShape{Style: Flat, MinLength: 1, MaxLength: 63, Words: []string{"aws", "cognito"}}
	if err := shape.Valid(); err != nil {
		t.Fatal(err)
	}
	for name, word := range map[string]string{
		"demo-dev-people": "", "a-w-s": "", "aws-dev-people": "aws", "demo-dev-laws": "aws", "demo-cognito-people": "cognito",
	} {
		err := Check(shape, name)
		var we *WordError
		if !errors.As(err, &we) {
			if word != "" || err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if we.Word != word || we.Name != name {
			t.Errorf("%s: %+v, want %q", name, we, word)
		}
	}
	shape.Words = []string{""}
	if shape.Valid() == nil {
		t.Error("an empty word is in every name")
	}
}
