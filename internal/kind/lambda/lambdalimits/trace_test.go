package lambdalimits

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Every call has a span, and none says who called, or for what.
func TestSpansSayNothingOfTheCaller(t *testing.T) {
	const secret = "caller-value-7"
	f := newFakeSTS(t)
	l := rowsLimiter(t, f) // before the provider is set, as either order must work
	recorder := tracetest.NewSpanRecorder()
	old := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(old) })
	ctx, parent := otel.Tracer("test").Start(context.Background(), "invocation")

	in := order{Customer: secret, Shop: "s"}
	cfg, err := configFor(l, ctx, in)
	if err != nil {
		t.Fatal(err)
	}

	// AWS's own errors name the resource, and otelaws would copy that text.
	status := http.StatusOK
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Amzn-Requestid", "req-9")
		w.WriteHeader(status)
		if status == http.StatusOK {
			fmt.Fprint(w, `{}`)
		} else if r.Header.Get("X-Amz-Target") != "" {
			fmt.Fprintf(w, `{"__type":"ValidationException","message":"no: %s"}`, secret)
		} else {
			fmt.Fprintf(w, `<Error><Code>AccessDenied</Code><Message>no: arn:aws:s3:::files/%s/x</Message></Error>`, secret)
		}
	}))
	t.Cleanup(target.Close)
	files := s3.NewFromConfig(cfg, func(o *s3.Options) { o.BaseEndpoint, o.UsePathStyle = &target.URL, true })
	table := dynamodb.NewFromConfig(cfg, func(o *dynamodb.Options) { o.BaseEndpoint = &target.URL })
	for _, status = range []int{http.StatusOK, http.StatusForbidden} {
		if out, err := files.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("files-" + secret), Key: aws.String(secret + "/x")}); err == nil {
			_ = out.Body.Close()
		} else if !strings.Contains(err.Error(), secret) {
			t.Errorf("the function does not get AWS's own error: %v", err)
		}
		_, _ = files.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("files"), Prefix: aws.String(secret + "/")})
		_, _ = table.Query(ctx, &dynamodb.QueryInput{TableName: aws.String("orders-" + secret), KeyConditionExpression: aws.String("pk = :k"),
			ProjectionExpression: aws.String("notes." + secret), ExpressionAttributeValues: map[string]types.AttributeValue{":k": &types.AttributeValueMemberS{Value: secret}}})
	}
	f.set(func() { f.answer = deny })
	if _, err := configFor(l, ctx, order{Customer: secret + "8", Shop: "s"}); err == nil {
		t.Fatal("no error")
	}
	parent.End()

	names := map[string]int{}
	for _, s := range recorder.Ended() {
		names[s.Name()+" "+s.Status().Code.String()]++
		if text := fmt.Sprintf("%s %v %v %v %v %v", s.Name(), s.Attributes(), s.Events(), s.Links(), s.Status(), s.SpanContext().TraceState()); strings.Contains(text, secret) || strings.Contains(text, "Statement") {
			t.Errorf("a span says too much: %s", text)
		}
		if s.Name() == "invocation" {
			continue
		}
		if s.Parent().SpanID() != parent.SpanContext().SpanID() {
			t.Errorf("%s is not part of the invocation", s.Name())
		}
		has := map[string]string{}
		for _, a := range s.Attributes() {
			has[string(a.Key)] = a.Value.String()
		}
		if has["aws.region"] != "ap-southeast-2" || has["http.response.status_code"] == "" || has["rpc.method"] == "" {
			t.Errorf("%s has %v", s.Name(), has)
		}
	}
	for name, want := range map[string]int{
		"STS.GetScopedCredentials " + codes.Unset.String(): 1, "STS.GetScopedCredentials " + codes.Error.String(): 1,
		"S3.GetObject " + codes.Unset.String(): 1, "S3.GetObject " + codes.Error.String(): 1,
		"DynamoDB.Query " + codes.Error.String(): 1,
	} {
		if names[name] != want {
			t.Errorf("%d spans of %s, want %d: %v", names[name], name, want, names)
		}
	}
}
