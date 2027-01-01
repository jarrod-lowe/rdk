package lambdaruntime

import (
	"context"
	"errors"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type failing struct{}

func (failing) Handle(context.Context, string) (string, error) { return "", errors.New("no") }

// The exporter makes an X-Ray annotation of the attributes that aws.xray.annotations names, and metadata of all
// others, which X-Ray cannot search:
// https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/v0.156.0/exporter/awsxrayexporter/internal/translator/segment.go
func TestATraceSaysTheClassification(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test")
	invoke, err := prepare(context.Background(), Classified("protected", func(context.Context) (Handler[string, string], error) {
		return failing{}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, span := tracer.Start(context.Background(), "invocation")
	if _, err := invoke(ctx, "in"); err == nil || err.Error() != "no" {
		t.Errorf("err = %v, want the handler's own", err)
	}
	span.End()
	got := map[string]string{}
	for _, a := range recorder.Ended()[0].Attributes() {
		got[string(a.Key)] = a.Value.String()
	}
	if len(got) != 2 || got["rdk_classification"] != "protected" || got["aws.xray.annotations"] != `["rdk_classification"]` {
		t.Errorf("attributes = %v", got)
	}
}

// What is wrong with New is said as without a classification.
func TestAClassifiedFunctionThatDoesNotStart(t *testing.T) {
	for name, newHandler := range map[string]func(context.Context) (Handler[string, string], error){
		"an error":   func(context.Context) (Handler[string, string], error) { return nil, errors.New("no") },
		"no handler": func(context.Context) (Handler[string, string], error) { return nil, nil },
	} {
		_, want := prepare(context.Background(), newHandler)
		_, got := prepare(context.Background(), Classified("protected", newHandler))
		if got == nil || want == nil || got.Error() != want.Error() {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}
