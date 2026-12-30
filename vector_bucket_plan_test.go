package main

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/vectorbucket"
)

// fakeVectors keeps one vector bucket in memory, and refuses to delete it while it has an index,
// as AWS's documentation says of the real one.
type fakeVectors struct {
	mu      sync.Mutex
	bucket  jsonMap // nil if there is none
	tags    jsonMap
	indexes []string
	calls   map[string]bool // the name of each
}

func (f *fakeVectors) setIndexes(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.indexes = names
}

// has says whether the bucket is there.
func (f *fakeVectors) has() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bucket != nil
}

func (f *fakeVectors) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in jsonMap
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/" { // IAM and STS, for the account's number
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	}
	_ = json.Unmarshal(body, &in)
	action := strings.TrimPrefix(r.URL.Path, "/")
	if strings.HasPrefix(action, "tags/") {
		action = map[string]string{"GET": "ListTagsForResource", "POST": "TagResource", "DELETE": "UntagResource"}[r.Method]
	}
	f.calls[action] = true
	refuse := func(status int, code, text string) {
		w.Header().Set("X-Amzn-Errortype", code)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(jsonMap{"message": text})
	}
	w.Header().Set("Content-Type", "application/json")
	if f.bucket == nil && action != "CreateVectorBucket" {
		refuse(http.StatusNotFound, "NotFoundException", "The specified vector bucket could not be found")
		return
	}
	out := jsonMap{}
	switch action {
	case "CreateVectorBucket":
		arn := "arn:aws:s3vectors:ap-southeast-2:123456789012:bucket/" + in["vectorBucketName"].(string)
		f.tags, _ = in["tags"].(jsonMap)
		f.bucket = jsonMap{"vectorBucketName": in["vectorBucketName"], "vectorBucketArn": arn, "creationTime": 1790000000, "encryptionConfiguration": jsonMap{"sseType": "AES256"}}
		out["vectorBucketArn"] = arn
	case "GetVectorBucket":
		out["vectorBucket"] = f.bucket
	case "ListTagsForResource":
		out["tags"] = f.tags
	case "TagResource":
		maps.Copy(f.tags, in["tags"].(jsonMap))
	case "DeleteVectorBucket":
		if len(f.indexes) > 0 {
			refuse(http.StatusConflict, "ConflictException", "The specified vector bucket is not empty")
			return
		}
		f.bucket = nil
	default:
		refuse(http.StatusBadRequest, "ValidationException", "not known here")
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

// Functions make the indexes, which are no change for Terraform. A deployment that would delete a
// vector bucket with one fails, and deletes no index. The provider makes only calls that the
// deploy roles may make.
func TestAVectorBucketWithIndexes(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeVectors{calls: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "vectors"), vectorbucket.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	write := func(description string) {
		writeFiles(t, dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}},
"module":{"search":{"source":"./vectors","name":"demo-dev-search","description":"` + description + `"}}}`})
	}
	run := func(args ...string) (string, error) {
		return terraformAt(server.URL, tf, dir, append(args, "-input=false", "-no-color")...)
	}
	write("Finds notes")
	initTerraform(t, tf, dir)
	if out, err := run("apply", "-auto-approve"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	fake.setIndexes("notes") // a function makes one
	if out, err := run("plan", "-detailed-exitcode"); err != nil {
		t.Errorf("an index is a change: %v\n%s", err, out)
	}
	write("Finds old notes")
	if out, err := run("apply", "-auto-approve"); err != nil || !strings.Contains(out, "0 added, 1 changed, 0 destroyed") {
		t.Errorf("want one change in place: %v\n%s", err, out)
	}
	if out, err := run("destroy", "-auto-approve"); err == nil || !strings.Contains(out, "not empty") || !fake.has() {
		t.Errorf("want it refused: %v\n%s", err, out)
	}
	fake.setIndexes()
	if out, err := run("destroy", "-auto-approve"); err != nil || fake.has() {
		t.Errorf("without an index: %v\n%s", err, out)
	}
	// What the roles have, in internal/bootstrap/static/roles.yaml.
	may := []string{"CreateVectorBucket", "DeleteVectorBucket", "GetVectorBucket", "ListTagsForResource", "TagResource", "UntagResource"}
	for call := range fake.calls {
		if !slices.Contains(may, call) {
			t.Errorf("the provider calls %s, which the deploy roles may not", call)
		}
	}
}
