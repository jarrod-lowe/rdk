package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/secret"
)

// fakeSecrets keeps the settings of one secret in memory. An administrator has given it a value,
// which nothing asks of it.
type fakeSecrets struct {
	mu     sync.Mutex
	secret jsonMap
	tags   map[string]string
	calls  []string // the changes, with what the roles' conditions look at
	reads  []string
	other  []string // requests that rdk's roles do not allow
}

func (f *fakeSecrets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	target := r.Header.Get("X-Amz-Target")
	if target == "" { // STS
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	}
	var in jsonMap
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &in)
	_, action, _ := strings.Cut(target, ".")
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	refuse := func(code string) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(jsonMap{"__type": code, "message": "no"})
	}
	if f.secret == nil && action != "CreateSecret" {
		refuse("ResourceNotFoundException")
		return
	}
	tag := func() {
		tags, _ := in["Tags"].([]any)
		for _, t := range tags {
			f.tags[t.(jsonMap)["Key"].(string)], _ = t.(jsonMap)["Value"].(string)
		}
	}
	const arn = "arn:aws:secretsmanager:ap-southeast-2:123456789012:secret:demo-dev-push-key-AbCdEf"
	id := jsonMap{"ARN": arn, "Name": "demo-dev-push-key"}
	delete(in, "ClientRequestToken")
	if tags, ok := in["Tags"].([]any); ok { // the provider has them in no order
		slices.SortFunc(tags, func(a, b any) int { return strings.Compare(a.(jsonMap)["Key"].(string), b.(jsonMap)["Key"].(string)) })
	}
	said, _ := json.Marshal(in)
	switch action {
	case "CreateSecret":
		f.secret, f.tags = jsonMap{}, map[string]string{}
		tag()
	case "TagResource":
		tag()
	case "UntagResource":
		for _, k := range in["TagKeys"].([]any) {
			delete(f.tags, k.(string))
		}
	case "DeleteSecret":
		f.secret = nil
	case "DescribeSecret":
		f.reads = append(f.reads, action)
		var tags []any
		for k, v := range f.tags {
			tags = append(tags, jsonMap{"Key": k, "Value": v})
		}
		out := jsonMap{"ARN": arn, "Name": in["SecretId"], "Tags": tags, "VersionIdsToStages": jsonMap{"v2": []string{"AWSCURRENT"}, "v1": []string{"AWSPREVIOUS"}}}
		out["Name"] = "demo-dev-push-key"
		_ = json.NewEncoder(w).Encode(out)
		return
	case "GetResourcePolicy":
		f.reads = append(f.reads, action)
		_ = json.NewEncoder(w).Encode(id)
		return
	default:
		f.other = append(f.other, action)
		refuse("AccessDeniedException")
		return
	}
	f.calls = append(f.calls, action+" "+string(said))
	_ = json.NewEncoder(w).Encode(id)
}

// The secret that rdk's module makes, through all that a definition can change. The apply role may
// not call UpdateSecret, which can replace the value, nor anything that reads or sets one. So
// everything has to be done with the few calls that it has.
func TestASecretThroughItsChanges(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeSecrets{}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "secret"), secret.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	module := func(description string, protected bool) string {
		return fmt.Sprintf(`"module":{"main":{"source":"./secret","name":"demo-dev-push-key","description":%q,"deletion_protection":%v}},`, description, protected)
	}
	for i, s := range []struct {
		name, module string
		want         []string // the changes that Secrets Manager got
	}{
		{"new", module("Signs", true), []string{`CreateSecret {"Description":"","Name":"demo-dev-push-key","Tags":[{"Key":"Purpose","Value":"Signs"},{"Key":"rdk:project","Value":"demo"}]}`}},
		{"another description", module("Signs: all, größer", true), []string{`TagResource {"SecretId":"ARN","Tags":[{"Key":"Purpose","Value":"Signs: all größer"}]}`}},
		{"no protection", module("Signs", false), []string{`TagResource {"SecretId":"ARN","Tags":[{"Key":"Purpose","Value":"Signs"},{"Key":"rdk:deletable","Value":"true"}]}`}},
		{"protection again", module("Signs", true), []string{`UntagResource {"SecretId":"ARN","TagKeys":["rdk:deletable"]}`}},
		{"no protection again", module("Signs", false), []string{`TagResource {"SecretId":"ARN","Tags":[{"Key":"rdk:deletable","Value":"true"}]}`}},
		{"gone", "", []string{`DeleteSecret {"RecoveryWindowInDays":30,"SecretId":"ARN"}`}},
	} {
		writeFiles(t, dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},` + s.module + `
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1,"default_tags":{"tags":{"rdk:project":"demo"}}}}}`})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		out, err := terraformAt(server.URL, tf, dir, "apply", "-input=false", "-no-color", "-auto-approve")
		fake.mu.Lock()
		calls, other := fake.calls, fake.other
		fake.calls = nil
		fake.mu.Unlock()
		if err != nil || len(other) > 0 {
			t.Fatalf("%s: %v, and the provider asked for %v, which the roles do not have\n%s", s.name, err, other, out)
		}
		for j := range calls {
			calls[j] = strings.ReplaceAll(calls[j], "arn:aws:secretsmanager:ap-southeast-2:123456789012:secret:demo-dev-push-key-AbCdEf", "ARN")
		}
		if !slices.Equal(calls, s.want) {
			t.Errorf("%s: Secrets Manager got\n%s\nand not\n%s", s.name, strings.Join(calls, "\n"), strings.Join(s.want, "\n"))
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
	}
	slices.Sort(fake.reads)
	if got := slices.Compact(fake.reads); !slices.Equal(got, []string{"DescribeSecret", "GetResourcePolicy"}) {
		t.Errorf("it read %v", got)
	}
}
