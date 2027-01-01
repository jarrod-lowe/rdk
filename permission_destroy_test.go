package main

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeLambda keeps one function's policy and that of its alias, as Lambda's API does, in memory.
type fakeLambda struct {
	mu         sync.Mutex
	statements map[string]map[string]any
	added      int
	most       int      // statements at one time
	other      []string // requests it does not know
}

// lambdaSeen is what a fakeLambda has and was asked, at one moment.
type lambdaSeen struct {
	statements  map[string]map[string]any
	added, most int
	other       []string
}

// seen is for the test, which runs beside the server.
func (f *fakeLambda) seen() lambdaSeen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return lambdaSeen{maps.Clone(f.statements), f.added, f.most, slices.Clone(f.other)}
}

func (f *fakeLambda) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	at := strings.Index(r.URL.Path, "/policy")
	resource := strings.TrimSuffix(permissionFunction+":"+r.URL.Query().Get("Qualifier"), ":")
	switch {
	case at >= 0 && r.Method == http.MethodPost:
		var in map[string]string
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !statementID.MatchString(in["StatementId"]) {
			w.Header().Set("X-Amzn-Errortype", "ValidationException")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"bad statement id ` + in["StatementId"] + `"}`))
			return
		}
		if _, taken := f.statements[in["StatementId"]]; taken {
			w.Header().Set("X-Amzn-Errortype", "ResourceConflictException")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"Message":"The statement id (` + in["StatementId"] + `) provided already exists."}`))
			return
		}
		condition := map[string]any{"ArnLike": map[string]string{"AWS:SourceArn": in["SourceArn"]}}
		if account := in["SourceAccount"]; account != "" {
			condition["StringEquals"] = map[string]string{"AWS:SourceAccount": account}
		}
		s := map[string]any{"Sid": in["StatementId"], "Effect": "Allow", "Action": in["Action"], "Resource": resource,
			"Principal": map[string]string{"Service": in["Principal"]}, "Condition": condition}
		f.statements[in["StatementId"]] = s
		f.added++
		f.most = max(f.most, len(f.statements))
		text, _ := json.Marshal(s)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"Statement": string(text)})
	case at >= 0 && r.Method == http.MethodGet && len(f.statements) > 0:
		var all []any
		for _, s := range f.statements {
			if s["Resource"] == resource {
				all = append(all, s)
			}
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

// statementID is what Lambda's API takes.
var statementID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)

const permissionFunction = "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-api"

// The text goes through terraform_data, so its value is known only once that is
// made: the permission is planned, and only the apply can refuse it.
const permissionRoot = `
variable "text" { type = string }
variable "service" { default = "events.amazonaws.com" }
variable "account" { default = null }

provider "aws" {
  region                      = "ap-southeast-2"
  access_key                  = "none"
  secret_key                  = "none"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_metadata_api_check     = true
  max_retries                 = 1
}

variable "again" { default = "" }

resource "terraform_data" "source" {
  input            = var.text
  triggers_replace = var.again
}

module "permission" {
  source       = "./permission"
  consumer       = "cron"
  function_arn   = "` + permissionFunction + `:live"
  service        = var.service
  source_account = var.account
  source_arn     = terraform_data.source.output == "null" ? null : terraform_data.source.output
}

resource "terraform_data" "after" { input = module.permission.function_arn }
`

// A source that turns out bad only while it is being applied must not make the
// permission, and must not stop the stack from being destroyed: that is the way
// out of a deployment that failed half way.
func TestABadSourceIsRefusedAndCanStillBeDestroyed(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "permission"), os.DirFS("internal/generate/static/invoke-permission")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"main.tf": permissionRoot,
		"pin.tf.json": pinnedProvider})
	initTerraform(t, tf, dir)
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
			t.Parallel()
			dir := cloneTerraform(t, dir)
			api := &fakeLambda{statements: map[string]map[string]any{}}
			server := httptest.NewServer(api)
			defer server.Close()
			run := func(command, text string) (string, error) {
				return terraformAt(server.URL, tf, dir, command, "-input=false", "-no-color", "-auto-approve", "-var=text="+text)
			}
			want := 0
			if tc.deployed {
				if out, err := run("apply", good); err != nil {
					t.Fatalf("apply: %v\n%s", err, out)
				}
				if want = 2; api.seen().added != 2 { // one for live, and one for the function
					t.Fatalf("a good source made %d permissions", api.seen().added)
				}
			}
			out, err := run("apply", tc.bad)
			if err == nil || !strings.Contains(out, "The source") {
				t.Errorf("apply: %v\n%s", err, out)
			}
			if api.seen().added != want {
				t.Errorf("%d permissions were made, want %d", api.seen().added, want)
			}
			if out, err := run("destroy", tc.bad); err != nil {
				t.Fatalf("destroy: %v\n%s", err, out)
			}
			if len(api.seen().statements) != 0 || len(api.seen().other) != 0 {
				t.Errorf("left %v; unexpected requests %v", api.seen().statements, api.seen().other)
			}
		})
	}
}

// Something that waits for the permission may have to be made before its old one is
// destroyed, as an API Gateway deployment often is. Terraform then does the same
// with what it depends on, so the new permission is made beside the old one, and
// must not have its statement id, even if they turn out to be the same otherwise.
// The definition has the longest name there can be, and the id must still fit.
func TestAPermissionCanBeReplacedByANewOneFirst(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "permission"), os.DirFS("internal/generate/static/invoke-permission")); err != nil {
		t.Fatal(err)
	}
	root := strings.Replace(permissionRoot, "input = module.permission.function_arn }", `
  input = module.permission.function_arn
  lifecycle { create_before_destroy = true }
}`, 1)
	if root == permissionRoot {
		t.Fatal("the root has no resource that waits for the permission")
	}
	named := strings.Replace(root, `"cron"`, `"`+strings.Repeat("c", 64)+`"`, 1)
	if named == root {
		t.Fatal("the root has no consumer to name")
	}
	root = named
	writeFiles(t, dir, map[string]string{"main.tf": root, "pin.tf.json": pinnedProvider})
	initTerraform(t, tf, dir)
	api := &fakeLambda{statements: map[string]map[string]any{}}
	server := httptest.NewServer(api)
	defer server.Close()

	const one, two = "arn:aws:events:ap-southeast-2:123456789012:rule/one", "arn:aws:events:ap-southeast-2:123456789012:rule/two"
	var vars []string
	run := func(command, option string) {
		t.Helper()
		args := append([]string{command, option, "-input=false", "-no-color"}, vars...)
		if out, err := terraformAt(server.URL, tf, dir, args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	for i, change := range [][]string{
		{"-var=text=" + one},
		{"-var=text=" + two},
		{"-var=text=" + two, "-var=service=scheduler.amazonaws.com"},
		{"-var=text=" + two, "-var=service=scheduler.amazonaws.com", "-var=account=123456789012"},
		// The source is made again, so its ARN is not known until then, and is the same.
		{"-var=text=" + two, "-var=service=scheduler.amazonaws.com", "-var=account=123456789012", "-var=again=yes"},
	} {
		vars = change
		run("apply", "-auto-approve")
		if api.seen().added != 2*(i+1) || len(api.seen().statements) != 2 {
			t.Fatalf("after %v: %d permissions were made, and there are now %v", change, api.seen().added, api.seen().statements)
		}
	}
	if api.seen().most != 4 {
		t.Errorf("there were at most %d permissions at one time, want 4: the old one was destroyed first, so this test shows nothing", api.seen().most)
	}
	// Nothing changed, so nothing is replaced.
	run("plan", "-detailed-exitcode")
	run("destroy", "-auto-approve")
	if len(api.seen().statements) != 0 || len(api.seen().other) != 0 {
		t.Errorf("left %v; unexpected requests %v", api.seen().statements, api.seen().other)
	}
}
