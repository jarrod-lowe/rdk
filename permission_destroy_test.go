package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeLambda keeps one function's policy, as Lambda's API does, in memory.
type fakeLambda struct {
	mu         sync.Mutex
	statements map[string]map[string]any
	added      int
	other      []string // requests it does not know
}

func (f *fakeLambda) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	at := strings.Index(r.URL.Path, "/policy")
	switch {
	case at >= 0 && r.Method == http.MethodPost:
		var in map[string]string
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s := map[string]any{"Sid": in["StatementId"], "Effect": "Allow", "Action": in["Action"], "Resource": permissionFunction,
			"Principal": map[string]string{"Service": in["Principal"]}, "Condition": map[string]any{"ArnLike": map[string]string{"AWS:SourceArn": in["SourceArn"]}}}
		f.statements[in["StatementId"]] = s
		f.added++
		text, _ := json.Marshal(s)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"Statement": string(text)})
	case at >= 0 && r.Method == http.MethodGet && len(f.statements) > 0:
		var all []any
		for _, s := range f.statements {
			all = append(all, s)
		}
		text, _ := json.Marshal(map[string]any{"Version": "2012-10-17", "Statement": all})
		_ = json.NewEncoder(w).Encode(map[string]string{"Policy": string(text), "RevisionId": "1"})
	case at >= 0 && r.Method == http.MethodGet:
		w.Header().Set("X-Amzn-Errortype", "ResourceNotFoundException")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"Message":"none"}`))
	case at >= 0 && r.Method == http.MethodDelete:
		delete(f.statements, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
		w.WriteHeader(http.StatusNoContent)
	default:
		f.other = append(f.other, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}
}

const permissionFunction = "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-api"

// The text goes through terraform_data, so its value is known only once that is
// made: the permission is planned, and only the apply can refuse it.
const permissionRoot = `
variable "endpoint" { type = string }
variable "text" { type = string }

provider "aws" {
  region                      = "ap-southeast-2"
  access_key                  = "none"
  secret_key                  = "none"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_metadata_api_check     = true
  max_retries                 = 1
  endpoints { lambda = var.endpoint }
}

resource "terraform_data" "source" { input = var.text }

module "permission" {
  source       = "./permission"
  consumer     = "cron"
  function_arn = "` + permissionFunction + `"
  service      = "events.amazonaws.com"
  source_arn   = terraform_data.source.output == "null" ? null : terraform_data.source.output
}

resource "terraform_data" "after" { input = module.permission.function_arn }
`

// A source that turns out bad only while it is being applied must not make the
// permission, and must not stop the stack from being destroyed: that is the way
// out of a deployment that failed half way.
func TestABadSourceIsRefusedAndCanStillBeDestroyed(t *testing.T) {
	tf := terraformBinary(t)
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "permission"), os.DirFS("internal/generate/static/invoke-permission")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"main.tf": permissionRoot,
		"pin.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}}}`})
	runTerraform(t, tf, dir, "init", "-input=false", "-no-color")
	const good = "arn:aws:events:ap-southeast-2:123456789012:rule/demo dev"
	for name, tc := range map[string]struct {
		bad      string
		deployed bool // whether a good source was applied before
	}{
		"null":              {"null", false},
		"any account":       {"arn:aws:events:ap-southeast-2:*:rule/x", false},
		"empty, after good": {"", true},
		"no account, after": {"arn:aws:s3:::x", true},
		"not an ARN, after": {"x", true},
	} {
		t.Run(name, func(t *testing.T) {
			api := &fakeLambda{statements: map[string]map[string]any{}}
			server := httptest.NewServer(api)
			defer server.Close()
			vars := func(text string) []string {
				return []string{"-input=false", "-no-color", "-auto-approve", "-var=endpoint=" + server.URL, "-var=text=" + text}
			}
			want := 0
			if tc.deployed {
				runTerraform(t, tf, dir, append([]string{"apply"}, vars(good)...)...)
				if want = 1; api.added != 1 {
					t.Fatalf("a good source made %d permissions", api.added)
				}
			}
			cmd := exec.Command(tf, append([]string{"apply"}, vars(tc.bad)...)...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "The source") {
				t.Errorf("apply: %v\n%s", err, out)
			}
			if api.added != want {
				t.Errorf("%d permissions were made, want %d", api.added, want)
			}
			runTerraform(t, tf, dir, append([]string{"destroy"}, vars(tc.bad)...)...)
			if len(api.statements) != 0 || len(api.other) != 0 {
				t.Errorf("left %v; unexpected requests %v", api.statements, api.other)
			}
		})
	}
}
