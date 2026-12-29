package lambdalimits

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// The wait is set with the function's own credentials, which no method gets.
func TestTheWaitUsesTheHiddenCredentials(t *testing.T) {
	var target, auth, body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		target, auth, body = r.Header.Get("X-Amz-Target"), r.Header.Get("Authorization"), string(b)
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	t.Setenv("AWS_REGION", "ap-southeast-2")
	wait, err := newWait(&baseCredentials, func(o *sqs.Options) { o.BaseEndpoint = &server.URL })
	if err != nil {
		t.Fatal(err)
	}
	if err := wait(t.Context(), "https://sqs.example.com/123456789012/q", "r", 60); err != nil {
		t.Fatal(err)
	}
	if target != "AmazonSQS.ChangeMessageVisibility" || !strings.Contains(auth, "Credential="+baseCredentials.AccessKeyID+"/") {
		t.Errorf("SQS got %s, signed %s", target, auth)
	}
	for _, want := range []string{`"VisibilityTimeout":60`, `"ReceiptHandle":"r"`, `"QueueUrl":"https://sqs.example.com/123456789012/q"`} {
		if !strings.Contains(body, want) {
			t.Errorf("SQS got %s, want %s", body, want)
		}
	}
}

func TestTheWaitNeedsTheHiddenCredentialsAndTheRegion(t *testing.T) {
	t.Setenv("AWS_REGION", "ap-southeast-2")
	if _, err := NewWait(); err == nil || !strings.Contains(err.Error(), "TakeCredentials") {
		t.Errorf("without the credentials: %v", err)
	}
	t.Setenv("AWS_REGION", "")
	if _, err := newWait(&baseCredentials); err == nil || !strings.Contains(err.Error(), "AWS_REGION") {
		t.Errorf("without a region: %v", err)
	}
}
