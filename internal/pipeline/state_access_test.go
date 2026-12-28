package pipeline

import (
	"bytes"
	"fmt"
	"io"
	"maps"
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
// dev's own state and lock and, for the apply role, the state of the default workspace,
// which nobody has. No other object, and a listing only under the project's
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
	case key == "terraform.tfstate" && read && b.apply: // not there, as below
		if b.objects[key] == nil {
			fail(http.StatusNotFound, "NoSuchKey")
		}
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
// default workspace if it is not told another, and it refuses to be told one that is not
// there yet once the bucket has any other: the first apply of a second environment.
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
		"AWS_CONFIG_FILE=/dev/null", "AWS_SHARED_CREDENTIALS_FILE=/dev/null", "AWS_EC2_METADATA_DISABLED=true", "CHECKPOINT_DISABLE=1", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
	const own, sibling = "acme/dev/terraform.tfstate", "acme/prod/terraform.tfstate"
	const other = `{"version": 4, "terraform_version": "1.0.0", "serial": 1, "lineage": "x", "outputs": {}, "resources": []}`
	state := `{"version": 4, "terraform_version": "1.0.0", "serial": 1, "lineage": "y", "outputs": {"x": {"value": "kept", "type": "string"}}, "resources": []}`
	for _, c := range []struct {
		name   string
		script string
		before map[string]string
	}{
		{"the first apply in the bucket", "apply.sh", nil},
		{"the first apply beside another environment", "apply.sh", map[string]string{sibling: other}},
		{"a later apply", "apply.sh", map[string]string{own: state}},
		{"a later apply beside another environment", "apply.sh", map[string]string{own: state, sibling: other}},
		{"the first plan in the bucket", "plan.sh", nil},
		{"the first plan beside another environment", "plan.sh", map[string]string{sibling: other}},
		{"a plan", "plan.sh", map[string]string{own: state}},
		{"a plan beside another environment", "plan.sh", map[string]string{own: state, sibling: other}},
	} {
		bucket.mu.Lock()
		bucket.apply, bucket.refused, bucket.objects = c.script == "apply.sh", nil, map[string][]byte{}
		for k, v := range c.before {
			bucket.objects[k] = []byte(v)
		}
		bucket.mu.Unlock()
		list := "none"
		if c.before[own] != "" {
			list = "exact"
		}
		s.set("FAKE_LIST=" + list)
		for _, left := range []string{".terraform", "backend_override.tf.json", "terraform.tfstate.d"} { // each job starts afresh
			if err := os.RemoveAll(filepath.Join(s.repo, "rdk-managed", "terraform", left)); err != nil {
				t.Fatal(err)
			}
		}
		code, out := s.run(c.script, "dev")
		if code != 0 {
			t.Errorf("%s: exit %d, and S3 refused %q\n%s", c.name, code, bucket.refused, out)
			continue
		}
		if len(bucket.refused) != 0 {
			t.Errorf("%s: S3 refused %q", c.name, bucket.refused)
		}
		want := maps.Clone(c.before)
		if c.script == "apply.sh" {
			if want == nil {
				want = map[string]string{}
			}
			want[own] = "kept"
		}
		if len(bucket.objects) != len(want) {
			t.Errorf("%s: the bucket has %q", c.name, bucket.objects)
		}
		for k, v := range want {
			if !strings.Contains(string(bucket.objects[k]), v) {
				t.Errorf("%s: %s is %q", c.name, k, bucket.objects[k])
			}
		}
	}
}
