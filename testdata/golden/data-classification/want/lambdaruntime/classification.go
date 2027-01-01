package lambdaruntime

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// classificationKey is the annotation of a trace with the classification of the function's data. A trace cannot
// have tags. To find traces by it in X-Ray: annotation.rdk_classification = "protected"
const classificationKey = "rdk_classification"

// Classified gives each trace of the function an annotation with the classification that the definition has, or rdk:none.
// It is on the invocation's span. The second attribute is what makes an annotation of the first: X-Ray's exporter
// makes metadata of all that it does not name, and X-Ray cannot search that.
func Classified[In, Out any](classification string, newHandler func(context.Context) (Handler[In, Out], error)) func(context.Context) (Handler[In, Out], error) {
	return func(ctx context.Context) (Handler[In, Out], error) {
		next, err := newHandler(ctx)
		if err != nil || next == nil {
			return nil, err
		}
		return classified[In, Out]{next, classification}, nil
	}
}

type classified[In, Out any] struct {
	next           Handler[In, Out]
	classification string
}

func (c classified[In, Out]) Handle(ctx context.Context, in In) (Out, error) {
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.String(classificationKey, c.classification),
		attribute.StringSlice("aws.xray.annotations", []string{classificationKey}),
	)
	return c.next.Handle(ctx, in)
}
