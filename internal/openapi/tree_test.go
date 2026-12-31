package openapi

import (
	"reflect"
	"strings"
	"testing"
)

func TestReadTree(t *testing.T) {
	for _, text := range []string{"a: 1\nb:\n  - x\n  - true\n  - null\n", "{\"a\": 1,\n\"b\": [\n\"x\", true, null]}"} {
		n, p := ReadTree([]byte(text), "steps.yaml")
		if p != nil {
			t.Fatal(p)
		}
		b := n.Get("b")
		if n.Kind != Map || n.Get("a").Kind != Number || n.Get("a").Text != "1" || b.Line != 2 || b.Key != "b" || b.Kind != List ||
			b.Items[0].Kind != Text || b.Items[1].Kind != Bool || !b.Items[1].Truth || b.Items[2].Kind != Null || n.Get("c") != nil || b.Get("x") != nil {
			t.Errorf("%+v", n)
		}
		if got, want := b.Value(), []any{"x", true, nil}; !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}

// What it says is for a file that has nothing to do with an API.
func TestAProblemOfATreeSaysNothingOfOpenAPI(t *testing.T) {
	deep := strings.Repeat("[", 300) + strings.Repeat("]", 300)
	for text, line := range map[string]int{"": 1, "a: 1\n---\nb: 2\n": 3, "a: &x 1\nb: *x\n": 1, "a: 1\na: 2\n": 2, "b:\n  <<: 1\n": 2, "a: [\n": 1, deep: 1} {
		_, p := ReadTree([]byte(text), "steps.yaml")
		if p == nil {
			t.Errorf("%.20q was read", text)
			continue
		}
		if s := p.String(); p.Line != line && line != 1 || p.Hint == "" || strings.Contains(s, "API") || strings.Contains(s, "$ref") {
			t.Errorf("%.20q: %s", text, s)
		}
	}
}
