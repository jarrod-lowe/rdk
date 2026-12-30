package bootstrap

import (
	"reflect"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"

	"github.com/jarrod-lowe/rdk/internal/perm"
)

// A repository's template has no explanations, and says what the commented one says. The
// parser drops CloudFormation's tags (!Sub), so the tokens are compared too, but for where they
// are on a line, as the template is indented less (narrow).
func TestTheTemplateWithoutCommentsSaysTheSame(t *testing.T) {
	t.Parallel()
	got, err := RolesTemplate(perm.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(got), BaseTemplateSHA256(), templateHashPlaceholder)
	if !reflect.DeepEqual(parseYAML(t, text), parseYAML(t, string(commentedRoles))) {
		t.Error("the two do not parse to the same")
	}
	type tok struct {
		kind  token.Type
		value string
	}
	tokens := func(text string) (all []tok, comments []string) {
		for _, tk := range lexer.Tokenize(text) {
			if tk.Type == token.CommentType {
				comments = append(comments, tk.Value)
			} else {
				all = append(all, tok{tk.Type, tk.Value})
			}
		}
		return all, comments
	}
	mine, left := tokens(text)
	source, _ := tokens(string(commentedRoles))
	if len(mine) < 1000 || !reflect.DeepEqual(mine, source) {
		t.Errorf("%d tokens, and %d in the source, or not the same ones", len(mine), len(source))
	}
	if len(left) != 2 {
		t.Errorf("there are other comments than the two lines at the top (put one that is after a value on a line of its own): %q", left)
	}
	if !strings.HasPrefix(text, "# ") || !strings.Contains(strings.SplitN(text, "\n", 3)[1], "internal/bootstrap/static/roles.yaml") {
		t.Errorf("it does not begin with where the explanations are: %.200s", text)
	}
}

func TestOnlyCommentsAreRemoved(t *testing.T) {
	t.Parallel()
	const source = "# one\na: \"x # y\"\nb: 'z' # after\n  # two\nc: |\n  # text\n  more\nd: >-\n  folded\n  # text\n\n# three\ne: x#y\nf: \"\n  # text\n  \"\n"
	const want = "a: \"x # y\"\nb: 'z' # after\nc: |\n  # text\n  more\nd: >-\n  folded\n  # text\n\ne: x#y\nf: \"\n  # text\n  \"\n"
	if got := string(withoutComments([]byte(source))); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestNarrow(t *testing.T) {
	t.Parallel()
	const source = "a:\n  b:\n    c:\n      - d: 1\n        e:\n          - f\n          - g: 2\n            h: 3\n      # why\n      - i: 4\n    j: 5\n\n  k:\n    l:\n      m:\n        n: 6\n      o: 7\n"
	const want = "a:\n  b:\n    c:\n     - d: 1\n       e:\n        - f\n        - g: 2\n          h: 3\n     # why\n     - i: 4\n    j: 5\n\n  k:\n    l:\n     m:\n      n: 6\n     o: 7\n"
	got := string(narrow([]byte(source)))
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if !reflect.DeepEqual(parseYAML(t, got), parseYAML(t, source)) {
		t.Error("the two do not say the same")
	}
}
