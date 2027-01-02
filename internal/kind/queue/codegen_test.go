package queue

import (
	"regexp"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/emit"
)

// The names of the schemas differ only in where the source's ends, and two queues of one function have one each.
func TestEachSchemaHasAReaderOfItsOwn(t *testing.T) {
	queue := func(name, message string) map[string]any {
		return map[string]any{"name": name, "description": "Jobs.", "schemas": []string{message}}
	}
	out := sent{}
	callers := []map[string]any{queue("work", "mailer/index-job"), queue("sweeps", "mailer-index-job"), queue("more", "index-job"), queue("again", "index-job")}
	if err := New().GenerateCalls("worker", callers, emit.Context{ModulePath: "example.com/x", Limited: map[string]bool{"worker": true}}, out); err != nil {
		t.Fatal(err)
	}
	text := out["queues/worker/queues.go"]
	types := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\t(\w+), err := limits\.New\[(.+)\]\(\)$`).FindAllStringSubmatch(text, -1) {
		if other, twice := types[m[1]]; twice {
			t.Errorf("%s reads both %s and %s", m[1], other, m[2])
		}
		types[m[1]] = m[2]
	}
	if len(types) != 3 {
		t.Errorf("got %v in\n%s", types, text)
	}
}
