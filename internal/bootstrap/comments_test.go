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

// The tokens above say nothing of how far in each is, and what they parse to does.
func TestIndentation(t *testing.T) {
	t.Parallel()
	const source = "a:\n  b:\n    # of the item\n    - c: 1\n      d:\n        - x\n        - y\n      e:\n        f: 2\n\n    - g\n  h: >-\n    some\n    text\n# last\ni: 3\n  # end\n"
	const want = "a:\n b:\n # of the item\n - c: 1\n   d:\n   - x\n   - y\n   e:\n    f: 2\n\n - g\n h: >-\n  some\n  text\n# last\ni: 3\n# end\n"
	got := string(indentLess([]byte(source)))
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if !reflect.DeepEqual(parseYAML(t, got), parseYAML(t, source)) {
		t.Error("the two do not parse to the same")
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
