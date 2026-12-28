package pipeline

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// stateBucket is S3 as one of the deploy roles sees the state bucket (roles.yaml):
// dev's own state and lock and no other object, and a listing only under the project's
// prefixes. Before the state is there, the apply role hears that it is not. The plan
// role, which may not list the bucket without a prefix, hears that it may not know.
type stateBucket struct {
	apply   bool
	mu      sync.Mutex
	objects map[string][]byte
	refused []string
}

func (b *stateBucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const own = "acme/dev/terraform.tfstate"
	_, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	fail := func(status int, code string) {
		if status == http.StatusForbidden {
			b.refused = append(b.refused, r.Method+" "+key+"?"+r.URL.RawQuery)
		}
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
	}
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case key == "" && read:
		prefix := r.URL.Query().Get("prefix")
		if prefix != "acme/" && !strings.HasPrefix(prefix, "acme/dev/") {
			fail(http.StatusForbidden, "AccessDenied")
			return
		}
		_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated>")
		for k := range b.objects {
			if strings.HasPrefix(k, prefix) {
				_, _ = fmt.Fprintf(w, "<Contents><Key>%s</Key><Size>1</Size></Contents>", k)
			}
		}
		_, _ = io.WriteString(w, "</ListBucketResult>")
	case key != own && key != own+".tflock", !read && !b.apply:
		fail(http.StatusForbidden, "AccessDenied")
	case r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
			body = unchunked(body)
		}
		b.objects[key] = body
		w.Header().Set("ETag", `"x"`)
	case r.Method == http.MethodDelete:
		delete(b.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case b.objects[key] == nil && b.apply:
		fail(http.StatusNotFound, "NoSuchKey")
	case b.objects[key] == nil:
		fail(http.StatusForbidden, "AccessDenied")
	default:
		w.Header().Set("ETag", `"x"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(b.objects[key])))
		if r.Method == http.MethodGet {
			_, _ = w.Write(b.objects[key])
		}
	}
}

// unchunked takes the lengths out of a body that the SDK sends in chunks.
func unchunked(body []byte) []byte {
	var out []byte
	for {
		head, rest, _ := bytes.Cut(body, []byte("\r\n"))
		size, _, _ := strings.Cut(string(head), ";")
		n, err := strconv.ParseInt(size, 16, 64)
		if err != nil || n == 0 || int(n)+2 > len(rest) {
			return out
		}
		out, body = append(out, rest[:n]...), rest[n+2:]
	}
}

// The scripts with a real terraform and its S3 backend, against a state bucket that
// answers as the roles' permissions make it. Terraform's init asks for the state of the
// default workspace if it is not told another, and that is one that no role may read.
func TestTerraformReadsNoStateButItsOwn(t *testing.T) {
	t.Parallel()
	terraform, err := exec.LookPath("terraform")
	if err != nil {
		missing(t, "terraform", err.Error())
	}
	s := newSandbox(t, sample())
	// It has no provider, so nothing is downloaded.
	s.write("rdk-managed/terraform/main.tf.json", `{"terraform": {"backend": {"s3": {}}}, "variable": {"deployment": {"type": "any"}}, "output": {"x": {"value": "kept"}}}`)
	s.write("rdk-managed/terraform/environments/dev.tfvars.json", "{}")
	s.write("rdk-managed/terraform/backend.s3.tfbackend", "key = \"terraform.tfstate\"\nworkspace_key_prefix = \"acme\"\nuse_lockfile = true\n"+
		"use_path_style = true\nskip_credentials_validation = true\nskip_requesting_account_id = true\nskip_region_validation = true\n")
	if err := os.Remove(filepath.Join(s.bin, "terraform")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(terraform, filepath.Join(s.bin, "terraform")); err != nil {
		t.Fatal(err)
	}
	bucket := &stateBucket{objects: map[string][]byte{}}
	server := httptest.NewServer(bucket)
	t.Cleanup(server.Close)
	s.set("AWS_ENDPOINT_URL_S3="+server.URL, "AWS_ACCESS_KEY_ID=x", "AWS_SECRET_ACCESS_KEY=x", "AWS_SESSION_TOKEN=", "AWS_PROFILE=",
		"AWS_CONFIG_FILE=/dev/null", "AWS_SHARED_CREDENTIALS_FILE=/dev/null", "AWS_EC2_METADATA_DISABLED=true", "CHECKPOINT_DISABLE=1", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1",
		"FAKE_LIST=exact")
	for _, step := range []struct {
		script string
		apply  bool
	}{{"apply.sh", true}, {"apply.sh", true}, {"plan.sh", false}} {
		bucket.mu.Lock()
		bucket.apply = step.apply
		bucket.mu.Unlock()
		if err := os.RemoveAll(filepath.Join(s.repo, "rdk-managed", "terraform", ".terraform")); err != nil { // each job starts afresh
			t.Fatal(err)
		}
		if code, out := s.run(step.script, "dev"); code != 0 {
			t.Fatalf("%s: exit %d, and S3 refused %q\n%s", step.script, code, bucket.refused, out)
		}
	}
	if len(bucket.refused) != 0 || !strings.Contains(string(bucket.objects["acme/dev/terraform.tfstate"]), "kept") || len(bucket.objects) != 1 {
		t.Errorf("S3 refused %q, and the bucket has %q", bucket.refused, bucket.objects)
	}
}
