package queue

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestTheFieldPicksTheMethod(t *testing.T) {
	type index struct{ Account string }
	type remove struct{ Path string }
	var got []string
	route := Several("task", map[string]Route{
		"index": To(func(_ context.Context, m Message[index]) error {
			got = append(got, "index "+m.Body.Account)
			return nil
		}),
		"remove": To(func(_ context.Context, m Message[remove]) error {
			got = append(got, "remove "+m.Body.Path+" "+m.ID)
			return nil
		}),
		"3": To(func(_ context.Context, m Message[remove]) error { got = append(got, "three"); return errors.New("no") }),
	})
	failed, logged, _ := dispatch(t, told, route, nil, messages(
		`{"task": "index", "account": "a"}`, `{"path": "p", "task": "\u0072emove"}`, `{"task": 3}`, `{"task": "secret"}`, `{"Task": "index"}`, `{"task": {"secret": 1}}`, `["secret"]`, `null`, `{"task": "index", "account": 7}`))
	if want := []string{"index a", "remove p m1", "three"}; !slices.Equal(got, want) {
		t.Errorf("the methods got %q", got)
	}
	if want := []string{"m2", "m3", "m4", "m5", "m6", "m7", "m8"}; !slices.Equal(failed, want) {
		t.Errorf("%v failed", failed)
	}
	for _, want := range []string{"it has no field task", "its field task has a value that none of them has", "it is no object"} {
		if !strings.Contains(logged, want) {
			t.Errorf("the log does not say %q:\n%s", want, logged)
		}
	}
	if strings.Contains(logged, "secret") {
		t.Errorf("the log has what is in a message:\n%s", logged)
	}
}
