package lambdalimits

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// A secret is read with the function's own credentials, which no limit gives out.
func TestASecretIsReadWithTheHiddenCredentials(t *testing.T) {
	var target, auth, body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		target, auth, body = r.Header.Get("X-Amz-Target"), r.Header.Get("Authorization"), string(b)
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_, _ = w.Write([]byte(`{"SecretString": "s3cr3t", "VersionId": "v1"}`))
	}))
	defer server.Close()
	t.Setenv("AWS_REGION", "ap-southeast-2")
	read, err := newSecretRead(&baseCredentials, func(o *secretsmanager.Options) { o.BaseEndpoint = &server.URL })
	if err != nil {
		t.Fatal(err)
	}
	text, version, err := read(t.Context(), "arn:x", "AWSCURRENT")
	if err != nil || text != "s3cr3t" || version != "v1" {
		t.Fatalf("%q, %q, %v", text, version, err)
	}
	if target != "secretsmanager.GetSecretValue" || !strings.Contains(auth, "Credential="+baseCredentials.AccessKeyID+"/") {
		t.Errorf("AWS got %s, signed %s", target, auth)
	}
	for _, want := range []string{`"SecretId":"arn:x"`, `"VersionStage":"AWSCURRENT"`} {
		if !strings.Contains(body, want) {
			t.Errorf("AWS got %s, want %s", body, want)
		}
	}
}

func TestReadingASecretNeedsTheHiddenCredentialsAndTheRegion(t *testing.T) {
	t.Setenv("AWS_REGION", "ap-southeast-2")
	if _, err := NewSecretRead(); err == nil || !strings.Contains(err.Error(), "TakeCredentials") {
		t.Errorf("without the credentials: %v", err)
	}
	t.Setenv("AWS_REGION", "")
	if _, err := newSecretRead(&baseCredentials); err == nil || !strings.Contains(err.Error(), "AWS_REGION") {
		t.Errorf("without a region: %v", err)
	}
}
