package lambdalimits

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// A message is sent with the function's own credentials, which no limit gives out.
func TestAMessageIsSentWithTheHiddenCredentials(t *testing.T) {
	var target, auth, body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		target, auth, body = r.Header.Get("X-Amz-Target"), r.Header.Get("Authorization"), string(b)
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		_, _ = w.Write([]byte(`{"MessageId":"m"}`))
	}))
	defer server.Close()
	t.Setenv("AWS_REGION", "ap-southeast-2")
	send, err := newSend(&baseCredentials, func(o *sqs.Options) { o.BaseEndpoint = &server.URL })
	if err != nil {
		t.Fatal(err)
	}
	if err := send(t.Context(), "https://sqs.example.com/123456789012/q", "hello"); err != nil {
		t.Fatal(err)
	}
	if target != "AmazonSQS.SendMessage" || !strings.Contains(auth, "Credential="+baseCredentials.AccessKeyID+"/") {
		t.Errorf("SQS got %s, signed %s", target, auth)
	}
	for _, want := range []string{`"MessageBody":"hello"`, `"QueueUrl":"https://sqs.example.com/123456789012/q"`} {
		if !strings.Contains(body, want) {
			t.Errorf("SQS got %s, want %s", body, want)
		}
	}
}

func TestSendingNeedsTheHiddenCredentialsAndTheRegion(t *testing.T) {
	t.Setenv("AWS_REGION", "ap-southeast-2")
	if _, err := NewSend(); err == nil || !strings.Contains(err.Error(), "TakeCredentials") {
		t.Errorf("without the credentials: %v", err)
	}
	t.Setenv("AWS_REGION", "")
	if _, err := newSend(&baseCredentials); err == nil || !strings.Contains(err.Error(), "AWS_REGION") {
		t.Errorf("without a region: %v", err)
	}
}
