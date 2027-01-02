package lambdaruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/lambdacontext"
	"go.opentelemetry.io/otel/trace"
)

type echo struct {
	fn func(ctx context.Context, in string) (string, error)
}

func (e echo) Handle(ctx context.Context, in string) (string, error) { return e.fn(ctx, in) }

func TestNewHandlerRunsOnceAcrossInvocations(t *testing.T) {
	calls := 0
	invoke, err := prepare(context.Background(), func(context.Context) (Handler[string, string], error) {
		calls++
		return echo{func(_ context.Context, in string) (string, error) { return in + "!", nil }}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		got, err := invoke(context.Background(), "hi")
		if err != nil || got != "hi!" {
			t.Fatalf("invoke = %q, %v; want hi!, nil", got, err)
		}
	}
	if calls != 1 {
		t.Errorf("newHandler ran %d times, want 1", calls)
	}
}

func TestHandlerErrorReturnedUnchanged(t *testing.T) {
	sentinel := errors.New("boom")
	invoke, err := prepare(context.Background(), func(context.Context) (Handler[string, string], error) {
		return echo{func(context.Context, string) (string, error) { return "", sentinel }}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, got := invoke(context.Background(), "x"); got != sentinel { //nolint:errorlint // it must be the same value, not a wrapped one
		t.Errorf("error = %v, want the very same error value", got)
	}
}

func TestNewHandlerFailureIsReturnedNotPanicked(t *testing.T) {
	sentinel := errors.New("no config")
	_, err := prepare(context.Background(), func(context.Context) (Handler[string, string], error) {
		return nil, sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Errorf("err = %v, want it to wrap %v", err, sentinel)
	}
}

func TestLoggerCarriesRequestAndTraceIDs(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(newLogHandler(&buf, slog.LevelInfo)))
	t.Cleanup(func() { slog.SetDefault(old) })

	tid, _ := trace.TraceIDFromHex("0102030405060708090a0b0c0d0e0f10")
	sid, _ := trace.SpanIDFromHex("0102030405060708")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid}))
	ctx = lambdacontext.NewContext(ctx, &lambdacontext.LambdaContext{AwsRequestID: "req-123"})

	invoke, err := prepare(context.Background(), func(context.Context) (Handler[string, string], error) {
		return echo{func(ctx context.Context, in string) (string, error) {
			slog.InfoContext(ctx, "working")
			return in, nil
		}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
		t.Fatalf("log line is not JSON: %q: %v", buf.String(), err)
	}
	if rec["request_id"] != "req-123" {
		t.Errorf("request_id = %v, want req-123; line %s", rec["request_id"], buf.String())
	}
	if rec["trace_id"] != "0102030405060708090a0b0c0d0e0f10" {
		t.Errorf("trace_id = %v; line %s", rec["trace_id"], buf.String())
	}
}

func TestLogRecordWithoutLambdaContextHasNoIDs(t *testing.T) {
	var buf bytes.Buffer
	slog.New(newLogHandler(&buf, slog.LevelInfo)).InfoContext(context.Background(), "cold")
	if strings.Contains(buf.String(), "request_id") || strings.Contains(buf.String(), "trace_id") {
		t.Errorf("unexpected ids in %s", buf.String())
	}
}

func TestNilHandlerWithNilErrorIsAnError(t *testing.T) {
	_, err := prepare(context.Background(), func(context.Context) (Handler[string, string], error) {
		return nil, nil
	})
	if err == nil || !strings.Contains(err.Error(), "nil handler") {
		t.Errorf("err = %v, want a nil-handler error rather than a later panic", err)
	}
}
