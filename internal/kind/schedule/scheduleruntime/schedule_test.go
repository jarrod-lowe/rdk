package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func start(t *testing.T, text string) Start {
	t.Helper()
	var s Start
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEachScheduleHasItsMethod(t *testing.T) {
	var got []string
	method := func(name string) Method {
		return func(_ context.Context, r Run) error {
			got = append(got, name+" "+r.DueAt.Format(time.RFC3339))
			return nil
		}
	}
	d, err := New(map[string]Method{"daily-sweep": method("sweep"), "report": method("report")})
	if err != nil {
		t.Fatal(err)
	}
	// As AWS fills it in: https://docs.aws.amazon.com/scheduler/latest/UserGuide/managing-schedule-context-attributes.html
	for _, text := range []string{`{"schedule":"report","due_at":"2027-03-22T18:59:43Z"}`, `{"due_at":"2027-03-23T15:30:00Z","schedule":"daily-sweep"}`} {
		if _, err := d.Handle(context.Background(), start(t, text)); err != nil {
			t.Error(err)
		}
	}
	if want := "report 2027-03-22T18:59:43Z, sweep 2027-03-23T15:30:00Z"; strings.Join(got, ", ") != want {
		t.Errorf("%v", got)
	}
}

// Lambda tries again, and counts the failure, only if it gets the error.
func TestAFailureReachesLambda(t *testing.T) {
	own := errors.New("no such table")
	d, err := New(map[string]Method{
		"fails":  func(context.Context, Run) error { return own },
		"panics": func(context.Context, Run) error { panic("oh") },
		"empty":  func(context.Context, Run) error { return ErrNotImplemented },
	})
	if err != nil {
		t.Fatal(err)
	}
	const due = `","due_at":"2027-03-22T18:59:43Z"}`
	if _, err := d.Handle(context.Background(), start(t, `{"schedule":"fails`+due)); err != own { //nolint:errorlint // it has to be the same, as Lambda reports its type
		t.Errorf("%v", err)
	}
	if _, err := d.Handle(context.Background(), start(t, `{"schedule":"empty`+due)); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("%v", err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic went no further, so Lambda takes the run for done")
			}
		}()
		_, _ = d.Handle(context.Background(), start(t, `{"schedule":"panics`+due))
	}()
}

func TestWhatIsNotARun(t *testing.T) {
	ran := false
	d, err := New(map[string]Method{"daily-sweep": func(context.Context, Run) error { ran = true; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		`{}`: "names no schedule",
		`{"schedule":"gone","due_at":"2027-03-22T18:59:43Z"}`: `"gone"`,
		`{"schedule":"daily-sweep"}`:                          "when it was due",
	} {
		if _, err := d.Handle(context.Background(), start(t, text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", text, err)
		}
	}
	if ran {
		t.Error("the method was called")
	}
	if _, err := New(map[string]Method{"a": nil}); err == nil {
		t.Error("a schedule without a method is taken")
	}
	if _, err := New(nil); err == nil {
		t.Error("no schedule at all is taken")
	}
}

func TestTheLogSaysWhichScheduleRuns(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	d, _ := New(map[string]Method{"daily-sweep": func(context.Context, Run) error { return nil }})
	if _, err := d.Handle(context.Background(), start(t, `{"schedule":"daily-sweep","due_at":"2027-03-22T18:59:43Z"}`)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "schedule=daily-sweep") || !strings.Contains(buf.String(), "due_at=2027-03-22T18:59:43") {
		t.Error(buf.String())
	}
}
