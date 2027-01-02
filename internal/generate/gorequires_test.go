package generate

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// A project is asked for what its own definitions need, once, and in one order.
func TestGoRequires(t *testing.T) {
	plain := parse.Definition{Kind: "lambda", Name: "a"}
	limited := parse.Definition{Kind: "lambda", Name: "b", Limits: []parse.Limit{{Name: "own"}}}
	paths := func(rs []emit.GoRequire) string {
		var out []string
		for _, r := range rs {
			out = append(out, r.Path)
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	own, limits := lambda.Kind{}.GoRequires(), lambda.Kind{}.LimitGoRequires(false)
	if got := GoRequires([]parse.Definition{{Kind: "s3-bucket"}, plain, plain}); paths(got) != paths(own) {
		t.Errorf("without limits: %v", got)
	}
	got := GoRequires([]parse.Definition{plain, limited})
	if paths(got) != paths(slices.Concat(own, limits)) {
		t.Errorf("with limits: %v", got)
	}
	rows := parse.Definition{Kind: "lambda", Name: "c", Limits: []parse.Limit{{Name: "one", Values: []offer.LimitValue{{Name: "id", Source: offer.FromRows}}}}}
	if got := GoRequires([]parse.Definition{rows, limited}); paths(got) != paths(slices.Concat(own, lambda.Kind{}.LimitGoRequires(true))) {
		t.Errorf("with ids from rows: %v", got)
	}
	// The client of SQS is only for a function that gets a client for a queue, by a connection that names schemas.
	work := parse.Definition{Kind: "queue", Name: "work"}
	sends := func(settings map[string]any) parse.Definition {
		return parse.Definition{Kind: "lambda", Name: "d", Connections: []parse.Connection{{Target: "work", Settings: settings}}}
	}
	if got := GoRequires([]parse.Definition{work, sends(map[string]any{"profile": "send"})}); paths(got) != paths(own) {
		t.Errorf("a function that sends by itself: %v", got)
	}
	if got := paths(GoRequires([]parse.Definition{work, sends(map[string]any{"schemas": []any{"index-job"}})})); !strings.Contains(got, "service/sqs") {
		t.Errorf("a function that sends messages of a schema: %v", got)
	}
	if !slices.Equal(got, GoRequires([]parse.Definition{limited, plain})) {
		t.Error("the order of the definitions counts")
	}
}
