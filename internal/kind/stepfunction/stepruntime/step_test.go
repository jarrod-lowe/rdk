package step

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

type job struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

func dispatcher(t *testing.T) *Dispatcher {
	t.Helper()
	d, err := New(kept{}, map[string]map[string]Route{"close-account": {
		"Erase": To(func(_ context.Context, j job) (job, error) {
			switch j.ID {
			case "bad":
				return job{}, errors.New("no luck")
			case "worse":
				panic("oh no")
			}
			return job{j.ID, j.Count + 1}, nil
		}),
		"Ask": Waiting(func(_ context.Context, j job, token Token) error {
			if string(token) != "secret-token" || j.ID != "a" {
				return errors.New("not what was sent")
			}
			return nil
		}),
		"Odd": To(func(context.Context, job) (func(), error) { return func() {}, nil }),
	}})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestEachStepGetsToItsMethod(t *testing.T) {
	for in, want := range map[string]string{
		`{"step_function":"close-account","step":"Erase","input":{"id":"a","count":1}}`:            `{"id":"a","count":2}`,
		`{"step_function":"close-account","step":"Ask","input":{"id":"a"},"token":"secret-token"}`: `null`,
	} {
		var call Call
		if err := json.Unmarshal([]byte(in), &call); err != nil {
			t.Fatal(err)
		}
		out, err := dispatcher(t).Handle(t.Context(), call)
		b, merr := json.Marshal(out)
		if err != nil || merr != nil || string(b) != want {
			t.Errorf("%s: %s, %v, %v", in, b, err, merr)
		}
	}
}

// Step Functions has to see a failure, and nothing of what the step was given.
func TestAFailureIsAnError(t *testing.T) {
	for in, want := range map[string]string{
		`{"step_function":"close-account","step":"Erase","input":{"id":"bad"}}`:                   "no luck",
		`{"step_function":"close-account","step":"Erase","input":null}`:                           "null",
		`{"step_function":"close-account","step":"Erase"}`:                                        "null",
		`{"step_function":"close-account","step":"Erase","input":{"id":"a","count":"alice@x"}}`:   "does not fit the type int of a field of job",
		`{"step_function":"close-account","step":"Erase","input":{"id":"a","count":987654321.5}}`: "does not fit the type int",
		`{"step_function":"close-account","step":"Erase","input":"alice"}`:                        "does not fit the type step.job",
		`{"step_function":"close-account","step":"Ask","input":{"id":"a"}}`:                       "no token",
		`{"step_function":"close-account","step":"Gone","input":{}}`:                              `no method for the step "Gone"`,
		`{"step_function":"other","step":"Erase","input":{}}`:                                     `the step function "other"`,
		`{"Records":[]}`: "names no step",
		`{"step_function":"close-account","step":"Odd","input":{}}`: "cannot be written as JSON",
	} {
		var call Call
		if err := json.Unmarshal([]byte(in), &call); err != nil {
			t.Fatal(err)
		}
		_, err := dispatcher(t).Handle(t.Context(), call)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "alice") || strings.Contains(err.Error(), "987654321") {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
	defer func() {
		if recover() == nil {
			t.Error("a panic did not go on")
		}
	}()
	_, _ = dispatcher(t).Handle(t.Context(), Call{StepFunction: "close-account", Step: "Erase", Input: json.RawMessage(`{"id":"worse"}`)})
}

// kept is a Handler with methods for steps that are gone from the file.
type kept struct{}

func (kept) Tidy(_ context.Context, j job) (job, error) {
	if j.ID == "bad" {
		return j, errors.New("no luck")
	}
	return job{"tidied", j.Count}, nil
}

func (kept) Ask(_ context.Context, _ job, token Token) error {
	if token != "secret-token" {
		return errors.New("no token")
	}
	return nil
}

func (kept) Other(string) {}

// A job that started before a step was renamed or removed still calls it.
func TestAStepThatIsGoneGetsToItsMethodIfThatIsThere(t *testing.T) {
	d := dispatcher(t)
	call := func(method, input string) (string, error) {
		out, err := d.Handle(t.Context(), Call{StepFunction: "close-account", Step: "Gone", Method: method, Input: json.RawMessage(input), Token: "secret-token"})
		return string(out.RawMessage), err
	}
	if out, err := call("Tidy", `{"id":"a","count":2}`); err != nil || out != `{"id":"tidied","count":2}` {
		t.Errorf("%s, %v", out, err)
	}
	if out, err := call("Ask", `{}`); err != nil || out != "null" {
		t.Errorf("%s, %v", out, err)
	}
	for _, c := range [][2]string{{"Tidy", `{"id":"bad"}`}, {"Tidy", `"alice"`}, {"Other", `{}`}, {"Nothing", `{}`}, {"", `{}`}} {
		if _, err := call(c[0], c[1]); err == nil || strings.Contains(err.Error(), "alice") {
			t.Errorf("%v: %v", c, err)
		}
	}
}

func TestATokenIsNotLogged(t *testing.T) {
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("asked", "token", Token("secret-token"))
	if strings.Contains(buf.String(), "secret-token") {
		t.Errorf("%s", buf.String())
	}
}

func TestNewWantsAMethodForEach(t *testing.T) {
	if _, err := New(nil, nil); err == nil {
		t.Error("no step is no mistake")
	}
	if _, err := New(nil, map[string]map[string]Route{"a": {"B": nil}}); err == nil {
		t.Error("a step without a method is no mistake")
	}
}
