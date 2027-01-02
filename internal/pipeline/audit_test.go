package pipeline

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/google/go-cmp/cmp"
)

// audited is the sample whose reports go to an address, but those of stage.
func audited(address string) Spec {
	spec := sample()
	for i := range spec.Environments {
		e := &spec.Environments[i]
		switch e.Type {
		case "prod":
			e.Audit = &Audit{Address: address, WaitSeconds: 120, WhenUnanswered: "stop"}
		case "dev":
			e.Audit = &Audit{Address: address, WaitSeconds: 120, WhenUnanswered: "continue"}
		}
	}
	return spec
}

// A project whose reports go nowhere gets nothing of this, so that nothing changes for it.
func TestTheAuditIsOnlyForAProjectWithAPlace(t *testing.T) {
	t.Parallel()
	without, with := render(t, sample()), render(t, audited("https://audit.example.com/rdk"))
	var added, changed []string
	for p, b := range with.managed {
		if old, ok := without.managed[p]; !ok {
			added = append(added, p)
		} else if !bytes.Equal(old, b) && p != "manifest.json" {
			changed = append(changed, p)
		}
	}
	slices.Sort(added)
	slices.Sort(changed)
	if diff := cmp.Diff([]string{"pipeline/audit-report.sh", "pipeline/audit.sh"}, added); diff != "" {
		t.Error(diff)
	}
	if diff := cmp.Diff([]string{"pipeline/actions/apply/action.yml", "pipeline/actions/check/action.yml", "pipeline/actions/plan/action.yml", "pipeline/environments.json"}, changed); diff != "" {
		t.Error(diff)
	}
	if diff := cmp.Diff(without.outside, with.outside); diff != "" {
		t.Errorf("a workflow differs, and with it perhaps what a job may do:\n%s", diff)
	}
	for p, b := range with.managed {
		mustNotContain(t, p, string(b), "@AUDIT@", "@END_AUDIT@")
	}
	mustNotContain(t, "environments.json", string(without.managed["pipeline/environments.json"]), "audit")
	var doc struct {
		Environments []struct {
			Name  string
			Audit *Audit
		}
	}
	if err := json.Unmarshal(with.managed["pipeline/environments.json"], &doc); err != nil {
		t.Fatal(err)
	}
	for _, e := range doc.Environments {
		if (e.Audit == nil) != (e.Name == "stage") || e.Name == "prod" && *e.Audit != (Audit{"https://audit.example.com/rdk", 120, "stop"}) {
			t.Errorf("%s: %+v", e.Name, e.Audit)
		}
	}
}

// A refusal has to come before anything that could change something, and the plan before the refusal.
func TestWhereTheAuditIsInTheActions(t *testing.T) {
	t.Parallel()
	r := render(t, audited("https://audit.example.com/rdk"))
	steps := func(action string) []step {
		var a struct {
			Runs struct {
				Steps []step `yaml:"steps"`
			} `yaml:"runs"`
		}
		if err := yaml.Unmarshal(r.managed["pipeline/actions/"+action+"/action.yml"], &a); err != nil {
			t.Fatal(err)
		}
		return a.Runs.Steps
	}
	at := func(steps []step, text string) int {
		n := slices.IndexFunc(steps, func(s step) bool { return strings.Contains(s.Run+" "+s.Uses, text) })
		if n < 0 {
			t.Fatalf("no step has %s", text)
		}
		return n
	}
	check := steps("check")
	if at(check, "audit-report.sh") < at(check, "/check.sh") {
		t.Error("the report is made before rdk is there")
	}
	plan := steps("plan")
	if n := at(plan, "audit.sh"); n != at(plan, "the reviewers of production")-1 || n < at(plan, "plan-comment.sh") || n < at(plan, "plan-failed.sh") || !strings.HasSuffix(plan[n].Run, "pull_request") || plan[n].If != "" {
		t.Errorf("plan asks in step %d: %+v", n, plan[n])
	}
	apply := steps("apply")
	before := at(apply, "before_deployment")
	if before < at(apply, "check-reviewers.sh") || before > at(apply, "configure-aws-credentials") || apply[before].If != "" {
		t.Errorf("apply asks in step %d: %+v", before, apply[before])
	}
	if last := apply[len(apply)-1]; !strings.HasSuffix(last.Run, "after_deployment") || last.If != "always() && steps.audit.outcome == 'success'" || last.Env["RDK_APPLY"] != "${{ steps.apply.outcome }}" {
		t.Errorf("the last step of apply: %+v", last)
	}
}

// The linters see the steps and the scripts that other projects do not have.
func TestAuditLint(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	render(t, audited("https://audit.example.com/rdk")).writeTo(t, dir)
	if path, err := exec.LookPath("shellcheck"); err == nil {
		for _, script := range []string{"audit.sh", "audit-report.sh"} {
			if out, err := exec.Command(path, "-x", "-P", "SCRIPTDIR", "-s", "bash", filepath.Join(dir, "rdk-managed", "pipeline", script)).CombinedOutput(); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		}
	}
	if path, err := exec.LookPath("actionlint"); err == nil {
		if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(path, "-no-color")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("actionlint: %v\n%s", err, out)
		}
	}
}

func TestMakingTheAuditReport(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		version, rdk string
		file, says   string
	}{
		"a release":           {"v1.2.3", `echo '{"level":"WARN","msg":"x"}'; echo '{"audit_report":{"audit_format":1}}'`, `{"audit_format":1}` + "\n", "made the audit report"},
		"a development build": {"dev", "exit 9", "", "::notice::rdk is a development build"},
		"rdk fails":           {"v1.2.3", "exit 1", "", "::warning::rdk audit made no report"},
		"no report":           {"v1.2.3", "echo '{}'", "", "::warning::rdk audit made no report"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, audited("https://audit.example.com"))
			s.write("rdk-managed/manifest.json", `{"rdk_version": "`+tt.version+`"}`)
			s.fake("go", "#!/bin/sh\necho "+s.bin+"/gopath\n")
			if err := os.MkdirAll(filepath.Join(s.bin, "gopath", "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			s.fake("gopath/bin/rdk", "#!/bin/sh\n[ \"$*\" = '--log-format=jsonl audit' ] || exit 8\n"+tt.rdk+"\n")
			code, out := s.run("audit-report.sh")
			if code != 0 {
				t.Errorf("exit %d", code)
			}
			mustContain(t, "log", out, tt.says)
			file, found := strings.CutPrefix(strings.TrimSpace(s.file(filepath.Join(s.tmp, "output"))), "report=")
			if found != (tt.file != "") || s.file(file) != tt.file {
				t.Errorf("the report is %q in %q", s.file(file), file)
			}
		})
	}
}

// answer is what the fake receiver says to one request. ID in its body is the id of the report that it got last.
type answer struct {
	status  int
	headers map[string]string
	body    string
	early   []int // other answers, before the real one
	hangs   bool
}

// request is one that the fake receiver got.
type request struct{ method, path, token, expect, body string }

// receiver is a fake audit system, and the part of GitHub that gives a job its tokens.
type receiver struct {
	*httptest.Server
	// mu is for what follows. asked takes it too, before and after, so a test may then read without it.
	mu             sync.Mutex
	submit, result []answer // the last one is for every later request too
	requests       []request
	tokens         int
	noTokens       bool
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{}
	r.Server = httptest.NewTLSServer(r)
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	body, _ := io.ReadAll(q.Body)
	r.mu.Lock()
	defer r.mu.Unlock()
	if q.URL.Path == "/github" {
		if q.Header.Get("Authorization") != "bearer request-token" || q.URL.Query().Get("audience") != r.URL+"/rdk" || q.URL.Query().Get("v") != "2" || r.noTokens {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		r.tokens++
		_, _ = fmt.Fprintf(w, `{"count": 1, "value": "signed.token-%d_x"}`, r.tokens)
		return
	}
	r.requests = append(r.requests, request{q.Method, q.RequestURI, q.Header.Get("Authorization"), q.Header.Get("Expect"), string(body)})
	from := &r.result
	if q.Method == http.MethodPost {
		from = &r.submit
	}
	a := (*from)[0]
	if len(*from) > 1 {
		*from = (*from)[1:]
	}
	if a.hangs {
		r.mu.Unlock()
		<-q.Context().Done()
		r.mu.Lock()
		return
	}
	for _, status := range a.early {
		w.Header().Set("Retry-After", "300") // not a Location, as newer versions of curl refuse an answer with two
		w.WriteHeader(status)
		w.Header().Del("Retry-After")
	}
	for k, v := range a.headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(a.status)
	_, _ = io.WriteString(w, strings.ReplaceAll(a.body, "ID", r.id()))
}

// id is that of the last report.
func (r *receiver) id() string {
	for _, q := range slices.Backward(r.requests) {
		if q.method == http.MethodPost {
			var doc struct{ Report struct{ ID string } }
			_ = json.Unmarshal([]byte(q.body), &doc)
			return doc.Report.ID
		}
	}
	return ""
}

var (
	taken    = answer{status: 202, headers: map[string]string{"Location": "/rdk/results/1"}}
	deciding = answer{status: 202}
)

func decision(status int, messages string) answer {
	return answer{status: status, body: `{"audit_format": 1, "report": {"id": "ID"}, "messages": [` + messages + `]}`}
}

// auditSandbox is a job that can ask the receiver. Its clock is a file, which sleep moves, so no test waits.
func auditSandbox(t *testing.T, r *receiver) *sandbox {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed")
	}
	s := newSandbox(t, audited(r.URL+"/rdk"))
	s.write(".rdk/audit/report.json", `{"audit_format": 1, "deployment": {"rdk_version": "v1.2.3"}, "bypasses": []}`)
	s.write("rdk/orders.yaml", "")
	s.fake("sleep", "#!/bin/sh\necho \"sleep $1\" >> \"$CALLS\"\necho $(($(cat \"$CALLS.clock\" 2>/dev/null || echo 0) + $1)) > \"$CALLS.clock\"\n")
	s.fake("date", "#!/bin/sh\necho $(($(/bin/date +%s) + $(cat \"$CALLS.clock\" 2>/dev/null || echo 0)))\n")
	s.fake("gh", "#!/bin/sh\necho \"gh $*\" >> \"$CALLS\"\n[ -z \"${FAKE_GH_FAIL:-}\" ] || exit 1\n"+
		`echo '[{"state": "approved", "environments": [{"name": "prod"}], "user": {"login": "some-login"}}, {"state": "rejected", "environments": [{"name": "prod"}], "user": {"login": "no-login"}}, {"state": "approved", "environments": [{"name": "other"}], "user": {"login": "other-login"}}]'`+"\n")
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	s.set("CURL_CA_BUNDLE="+ca, "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1",
		"ACTIONS_ID_TOKEN_REQUEST_URL="+r.URL+"/github?v=2", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=request-token",
		"GITHUB_STEP_SUMMARY="+filepath.Join(s.tmp, "summary"), "GITHUB_RUN_ID=77", "GITHUB_RUN_ATTEMPT=2", "GITHUB_SHA=c0ffee", "GITHUB_REF=refs/heads/main")
	return s
}

// asked runs the script, after which the receiver has forgotten nothing of this run and all of the one before.
func (s *sandbox) asked(r *receiver, submit, result []answer, args ...string) (int, string) {
	s.t.Helper()
	r.mu.Lock()
	r.submit, r.result, r.requests = slices.Clone(submit), slices.Clone(result), nil
	r.mu.Unlock()
	for _, f := range []string{s.calls, s.calls + ".clock", filepath.Join(s.tmp, "summary")} {
		_ = os.Remove(f)
	}
	code, out := s.run("audit.sh", args...)
	r.mu.Lock()
	defer r.mu.Unlock()
	// The one line that may have a token is the one that hides it.
	var rest []string
	for line := range strings.Lines(out) {
		if !strings.HasPrefix(line, "::add-mask::") {
			rest = append(rest, line)
		}
	}
	out = strings.Join(rest, "")
	mustNotContain(s.t, "output", out+s.summary()+s.log(), "signed.token", "request-token")
	if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-audit.*")); len(left) > 0 {
		s.t.Errorf("files are left: %v", left)
	}
	return code, out
}

func (s *sandbox) summary() string { return s.file(filepath.Join(s.tmp, "summary")) }

func (s *sandbox) sleeps() string {
	var out []string
	for line := range strings.Lines(s.log()) {
		if n, ok := strings.CutPrefix(line, "sleep "); ok {
			out = append(out, strings.TrimSpace(n))
		}
	}
	return strings.Join(out, " ")
}

func TestAnAuditThatAllows(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	code, out := s.asked(r, []answer{{status: 202, headers: taken.headers, early: []int{102, 103}}}, []answer{deciding, {status: 200, early: []int{103}, body: decision(200, "").body}}, "prod", "before_deployment")
	if code != 0 || strings.Contains(out, "::") || !strings.Contains(out, "allows this for prod") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if len(r.requests) != 3 || r.requests[0].method != "POST" || r.requests[0].path != "/rdk" || r.requests[1].method != "GET" || r.requests[1].path != "/rdk/results/1" || r.requests[1].body != "" {
		t.Fatalf("%+v", r.requests)
	}
	tokens := map[string]bool{}
	for _, q := range r.requests {
		tokens[q.token] = true
		if !strings.HasPrefix(q.token, "Bearer signed.token-") || q.expect != "" {
			t.Errorf("%+v", q)
		}
	}
	if len(tokens) != 3 {
		t.Errorf("a token was used twice: %v", tokens)
	}
	if s.sleeps() != "2 5" {
		t.Errorf("waited %s", s.sleeps())
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(r.requests[0].body), &sent); err != nil {
		t.Fatal(err)
	}
	type m = map[string]any
	const web = "https://github.com/Acme-Org/acme"
	if diff := cmp.Diff(m{
		"audit_format": 1.0, "bypasses": []any{},
		"deployment": m{"rdk_version": "v1.2.3", "approved_by": []any{"some-login"}},
		"report": m{"id": "1508062318-77-2-prod-before_deployment", "moment": "before_deployment", "environment": "prod", "repository": "Acme-Org/acme",
			"commit": "c0ffee", "run": web + "/actions/runs/77", "attempt": 2.0},
		"source": m{"clone_url": web + ".git", "ref": "refs/heads/main", "commit": "c0ffee", "commit_url": web + "/tree/c0ffee", "pull_request": nil},
	}, sent); diff != "" {
		t.Error(diff)
	}
	mustContain(t, "summary", s.summary(), "### Audit of prod", "allows this for prod")
}

func TestAnAuditOfAPullRequest(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	s.set("GITHUB_EVENT_PATH=" + s.write("event.json", `{"pull_request": {"number": 12, "html_url": "https://github.com/Acme-Org/acme/pull/12", "head": {"sha": "beef"}}}`))
	code, out := s.asked(r, []answer{taken}, []answer{decision(403, "")}, "prod", "pull_request")
	if code != 1 || !strings.Contains(out, "::error::the audit system at 127.0.0.1") || !strings.Contains(out, "refuses this change for prod") || !strings.Contains(out, "It does not say why") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "report", r.requests[0].body, `"pull_request":{"number":12,"url":"https://github.com/Acme-Org/acme/pull/12","commit":"beef"}`, `"moment":"pull_request"`)
	mustNotContain(t, "report", r.requests[0].body, "approved_by", "result")
	mustNotContain(t, "calls", s.log(), "gh ") // its job may not read that
}

func TestAnEnvironmentWithNoPlace(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	if code, out := s.asked(r, nil, nil, "stage", "before_deployment"); code != 0 || len(r.requests) > 0 || !strings.Contains(out, "no policy names a place") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	s.replaceInEnvironments(r.URL, "http://127.0.0.1")
	if code, out := s.asked(r, nil, nil, "dev", "before_deployment"); code != 1 || len(r.requests) > 0 || !strings.Contains(out, "::error::cannot read where") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// Each row of the table of errors in the design, for both sorts of request, and for both values of
// when_unanswered: prod stops, and dev goes on.
func TestWhenAnAuditGivesNoDecision(t *testing.T) {
	t.Parallel()
	html := "<!DOCTYPE html><title>Welcome</title>"
	ok := decision(200, "").body
	type row struct {
		answer       answer
		submit, asks string // what it says went wrong
		again        bool
	}
	rows := map[string]row{
		"200 of a web page": {answer{status: 200, body: html}, "it answered 200, which is no answer", "without a result of audit_format 1", false},
		"200 of nothing":    {answer{status: 200}, "it answered 200", "without a result of audit_format 1", false},
		"200 twice":         {answer{status: 200, body: ok + ok}, "it answered 200", "without a result of audit_format 1", false},
		"200 of another form": {answer{status: 200, body: strings.Replace(ok, "1", "2", 1)}, "it answered 200",
			"without a result of audit_format 1", false},
		"200 for another report": {answer{status: 200, body: strings.Replace(ok, "ID", "other", 1)}, "it answered 200", "its answer (200) is for another report", false},
		"200 without an id":      {answer{status: 200, body: `{"audit_format": 1, "report": "ID"}`}, "it answered 200", "its answer (200) is for another report", false},
		"200 without a list":     {answer{status: 200, body: `{"audit_format": 1, "report": {"id": "ID"}, "messages": "no!"}`}, "it answered 200", "are not a list", false},
		"200 of too much":        {answer{status: 200, body: strings.Repeat("x", 1<<20+1)}, "larger than 1 MiB", "larger than 1 MiB", false},
		"204":                    {answer{status: 204}, "it answered 204", "it answered 204", false},
		"302":                    {answer{status: 302, headers: map[string]string{"Location": "/elsewhere"}}, "the address has moved", "the address has moved", false},
		"400":                    {answer{status: 400}, "cannot read this format of report (400)", "does not understand the request for its result (400)", false},
		"422":                    {answer{status: 422}, "cannot read this format of report (422)", "does not understand the request for its result (422)", false},
		"401":                    {answer{status: 401}, "does not accept GitHub's token (401)", "does not accept GitHub's token (401)", false},
		"403 of a gateway":       {answer{status: 403}, "does not let this repository submit a report, or a firewall refused (403)", "without a result of audit_format 1", false},
		"403 for another report": {answer{status: 403, body: strings.Replace(ok, "ID", "other", 1)}, "(403)", "its answer (403) is for another report", false},
		"404":                    {answer{status: 404}, "the address in the policy is probably wrong (404)", "has lost the result (404)", false},
		"405":                    {answer{status: 405}, "the address in the policy is probably wrong (405)", "has lost the result (405)", false},
		"410":                    {answer{status: 410}, "the address in the policy is probably wrong (410)", "has lost the result (410)", false},
		"413":                    {answer{status: 413}, "the report is too large for it (413)", "does not accept the request (413)", false},
		"418":                    {answer{status: 418}, "does not accept the request (418)", "does not accept the request (418)", false},
		"408":                    {answer{status: 408}, "it is busy (408)", "it is busy (408)", true},
		"425":                    {answer{status: 425}, "it is busy (425)", "it is busy (425)", true},
		"429":                    {answer{status: 429}, "it is busy (429)", "it is busy (429)", true},
		"500":                    {answer{status: 500}, "it has a fault (500)", "it has a fault (500)", true},
		"503":                    {answer{status: 503, body: html}, "it has a fault (503)", "it has a fault (503)", true},
	}
	for _, asking := range []bool{false, true} {
		t.Run(fmt.Sprintf("asking for the result %v", asking), func(t *testing.T) {
			t.Parallel()
			r := newReceiver(t)
			s := auditSandbox(t, r)
			for _, name := range slices.Sorted(maps.Keys(rows)) {
				c := rows[name]
				submit, result, says, sent := []answer{c.answer}, []answer{decision(200, "")}, c.submit, 1
				if asking {
					submit, result, says, sent = []answer{taken}, []answer{c.answer}, c.asks, 2
				}
				if c.again { // the first, and 2, 7, 17, 37, 57, 77, 97 and 117 seconds after it
					sent = 9
					says += ". The 120 seconds of wait_seconds in the policy are over"
				}
				code, out := s.asked(r, submit, result, "prod", "before_deployment")
				if code != 1 || len(r.requests) != sent || strings.Count(out, "::error::") != 1 || !strings.Contains(out, says) || !strings.Contains(out, "when_unanswered is stop for prod, so nothing is deployed") {
					t.Errorf("%s: exit %d after %d requests, want %d and %q:\n%s", name, code, len(r.requests), sent, says, out)
				}
				if !strings.Contains(s.summary(), "No decision: ") {
					t.Errorf("%s: the summary is %q", name, s.summary())
				}
				mustNotContain(t, name, out, "<!DOCTYPE")
				if !c.again {
					code, out = s.asked(r, submit, result, "dev", "before_deployment")
					if code != 0 || strings.Count(out, "::warning::") != 1 || strings.Contains(out, "::error::") || !strings.Contains(out, "when_unanswered is continue for dev, so this goes on without one") {
						t.Errorf("%s, in dev: exit %d:\n%s", name, code, out)
					}
				}
			}
		})
	}
}

// What is tried again has the same report, and a token of its own.
func TestAnAuditThatIsBusyAtFirst(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	after := func(status int, seconds string) answer {
		return answer{status: status, headers: map[string]string{"Retry-After": seconds, "Location": "/rdk/results/1"}}
	}
	code, out := s.asked(r, []answer{after(503, "7"), {status: 429}, after(202, "")}, []answer{after(202, "30"), {status: 500}, after(202, "0"), after(202, "Wed, 21 Oct 2026 07:28:00 GMT"), decision(200, "")}, "prod", "before_deployment")
	if code != 0 || len(r.requests) != 8 || s.sleeps() != "7 2 2 30 5 1 10" {
		t.Errorf("exit %d after %d requests and waits of %s:\n%s", code, len(r.requests), s.sleeps(), out)
	}
	if r.requests[0].body != r.requests[2].body || r.requests[0].token == r.requests[2].token {
		t.Error("the second try has another report, or the same token")
	}
}

func TestAnAuditThatTakesTooLong(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	code, out := s.asked(r, []answer{taken}, []answer{deciding}, "prod", "before_deployment")
	if code != 1 || !strings.Contains(out, "it is still deciding. The 120 seconds of wait_seconds in the policy are over") || !strings.HasPrefix(s.sleeps(), "2 5 10 20 20 20 20 20") {
		t.Errorf("exit %d after waits of %s:\n%s", code, s.sleeps(), out)
	}
	// It is no use to ask before the receiver says, nor to keep a job waiting for what will not come.
	code, out = s.asked(r, []answer{taken}, []answer{{status: 202, headers: map[string]string{"Retry-After": "300"}}}, "dev", "before_deployment")
	if code != 0 || s.sleeps() != "2" || !strings.Contains(out, "It says to ask again after 300 seconds, and wait_seconds in the policy is 120 in all") {
		t.Errorf("exit %d after waits of %s:\n%s", code, s.sleeps(), out)
	}
	// The answer to the report says when to ask first.
	later := func(seconds string) []answer {
		return []answer{{status: 202, headers: map[string]string{"Location": "/rdk/results/1", "Retry-After": seconds}}}
	}
	code, out = s.asked(r, later("10"), []answer{decision(200, "")}, "dev", "before_deployment")
	if code != 0 || s.sleeps() != "10" || len(r.requests) != 2 {
		t.Errorf("exit %d after waits of %s:\n%s", code, s.sleeps(), out)
	}
	code, out = s.asked(r, later("300"), []answer{decision(200, "")}, "prod", "before_deployment")
	if code != 1 || s.sleeps() != "" || len(r.requests) != 1 || !strings.Contains(out, "It says to ask again after 300 seconds") {
		t.Errorf("exit %d after waits of %s:\n%s", code, s.sleeps(), out)
	}
	// One second in all, for a receiver that never answers.
	s.replaceInEnvironments(`"wait_seconds": 120`, `"wait_seconds": 1`)
	code, out = s.asked(r, []answer{{hangs: true}}, nil, "prod", "before_deployment")
	if code != 1 || !strings.Contains(out, "there was no answer in 1 seconds. It is down or slow") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestAnAuditThatCannotBeAsked(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	r.noTokens = true
	code, out := s.asked(r, nil, nil, "prod", "before_deployment")
	if code != 1 || len(r.requests) > 0 || s.sleeps() == "" || !strings.Contains(out, "GitHub gave this job no identity token") {
		t.Errorf("no token: exit %d:\n%s", code, out)
	}
	r.noTokens = false
	s.set("ACTIONS_ID_TOKEN_REQUEST_URL=")
	code, out = s.asked(r, nil, nil, "prod", "before_deployment")
	if code != 1 || s.sleeps() != "" || !strings.Contains(out, "GitHub gave this job no identity token") {
		t.Errorf("nobody to ask for a token: exit %d:\n%s", code, out)
	}
	if err := os.Remove(filepath.Join(s.repo, ".rdk", "audit", "report.json")); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{"prod": 1, "dev": 0} {
		if code, out := s.asked(r, nil, nil, name, "before_deployment"); code != want || !strings.Contains(out, "there is no report to send, as this project's rdk is a development build") {
			t.Errorf("no report, %s: exit %d:\n%s", name, code, out)
		}
	}
}

func TestAnAuditThatNobodyAnswers(t *testing.T) {
	t.Parallel()
	r, gone := newReceiver(t), httptest.NewTLSServer(nil)
	s := auditSandbox(t, r)
	gone.Close()
	// GitHub gives a token for that address here.
	r.Server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"value": "signed.token"}`) })
	s.replaceInEnvironments(r.URL, gone.URL)
	code, out := s.asked(r, nil, nil, "prod", "before_deployment")
	if code != 1 || !strings.Contains(out, "nothing answers there. It is down or slow, or the address in the policy is wrong") || len(strings.Fields(s.sleeps())) < 8 {
		t.Errorf("exit %d after waits of %s:\n%s", code, s.sleeps(), out)
	}
}

// GitHub's token goes to the address in the policy, and nowhere else.
func TestWhereTheResultMayBe(t *testing.T) {
	t.Parallel()
	r, other := newReceiver(t), newReceiver(t)
	s := auditSandbox(t, r)
	host := strings.TrimPrefix(r.URL, "https://")
	for location, path := range map[string]string{ // the path that is asked for, or nothing
		"/a/b?c=d":                    "/a/b?c=d",
		r.URL + "/a":                  "/a",
		"HTTPS://" + host + "/a#part": "/a",
		r.URL:                         "/",
		r.URL + "?a=b":                "/?a=b",
		"//" + host + "/a":            "/a",
		"results/1":                   "/results/1",
		"?id=1":                       "/rdk?id=1",
		"/a[1-3]{x}":                  "/a[1-3]{x}",
		other.URL + "/a":              "",
		"//" + strings.TrimPrefix(other.URL, "https://"): "",
		"http://" + host + "/a":                          "",
		"https://127.0.0.1/a":                            "",
		"https://user@" + host + "/a":                    "",
		"https://" + host + "@evil.example":              "",
		"https://" + host + ".evil.example":              "",
		"/\\evil.example/":                               "",
		"https:evil.example":                             "",
		"file:///etc/passwd":                             "",
		"/a b":                                           "",
		"/" + strings.Repeat("a", 3000):                  "",
		"":                                               "",
	} {
		code, out := s.asked(r, []answer{{status: 202, headers: map[string]string{"Location": location}}}, []answer{decision(200, "")}, "prod", "before_deployment")
		if path == "" {
			if code != 1 || len(r.requests) != 1 || !strings.Contains(out, "it took the report (202), and") {
				t.Errorf("%q: exit %d after %d requests:\n%s", location, code, len(r.requests), out)
			}
			mustNotContain(t, location, out, "evil.example")
			continue
		}
		if code != 0 || len(r.requests) != 2 || r.requests[1].path != path {
			t.Errorf("%q: exit %d after %+v, want %s:\n%s", location, code, r.requests[1:], path, out)
		}
	}
	if len(other.requests) > 0 {
		t.Errorf("another host was asked: %+v", other.requests)
	}
}

func TestAnAuditThatRefuses(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	body := `{"audit_format": 1, "report": {"id": "ID"}, "reference": "AUD-1234", "messages": [
		{"level": "notice", "text": "The last review was in May"},
		{"level": "strange", "text": "Something", "file": "rdk/gone.yaml"},
		{"level": "error", "text": "Needs 100% protection", "resource": "orders", "file": "rdk/orders.yaml"}, {"level": "error"}, 7]}`
	code, out := s.asked(r, []answer{taken}, []answer{{status: 403, body: body}}, "dev", "before_deployment") // also where when_unanswered is continue
	if code != 1 {
		t.Errorf("exit %d", code)
	}
	_, got, _ := strings.Cut(out, "\n")
	host := strings.TrimPrefix(r.URL, "https://")
	if diff := cmp.Diff(`::error file=rdk/orders.yaml,title=Audit::orders: Needs 100%25 protection
::warning title=Audit::Something (rdk/gone.yaml)
::notice title=Audit::The last review was in May
2 messages had no text that rdk can read.
::error::the audit system at `+host+` refuses the deployment to dev, so it stops here, and nothing has changed (reference AUD-1234). Its messages say why
`, got); diff != "" {
		t.Error(diff)
	}
	if diff := cmp.Diff(`### Audit of dev

the audit system at `+host+` refuses the deployment to dev, so it stops here, and nothing has changed (reference AUD\-1234).

- **error**: orders\: Needs 100\% protection \(rdk\/orders\.yaml\)
- **warning**: Something \(rdk\/gone\.yaml\)
- **notice**: The last review was in May

2 messages had no text that rdk can read.
`, s.summary()); diff != "" {
		t.Error(diff)
	}
	// A level never changes the decision, and a 403 stops whatever its messages are.
	if code, out := s.asked(r, []answer{taken}, []answer{decision(200, `{"level": "error", "text": "Bad"}`)}, "prod", "before_deployment"); code != 0 || !strings.Contains(out, "::error title=Audit::Bad\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if code, out := s.asked(r, []answer{taken}, []answer{{status: 403, body: `{"audit_format": 1, "report": {"id": "ID"}, "messages": "no!"}`}}, "dev", "before_deployment"); code != 1 || !strings.Contains(out, "refuses the deployment") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// What the receiver writes is a stranger's text.
func TestHostileMessagesOfAnAudit(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	s.write("rdk/a b.yaml", "")
	body := decision(200, strings.Join([]string{
		`{"level": "error", "text": "a\n::set-env name=X::y\r\n::stop-commands::z ##[group]%0A::error::"}`,
		`{"level": "error", "text": "\u001b[31m<img src=x> [link](https://evil.example) ` + "`code`" + ` @someone | *b*\u202e\u200b", "resource": "x\n::y"}`,
		`{"level": "error", "text": "up", "file": "../../etc/passwd"}`,
		`{"level": "error", "text": "root", "file": "/etc/passwd"}`,
		`{"level": "error", "text": "list", "file": "rdk/orders.yaml,title=x::y"}`,
		`{"level": "error", "text": "lines", "file": "rdk/orders.yaml\n::error::z"}`,
		`{"level": "error", "text": "space", "file": "rdk/a b.yaml"}`,
		`{"level": "notice", "text": "` + strings.Repeat("é", 5000) + `"}`,
	}, ",")).body
	body = strings.Replace(body, `"messages"`, `"reference": "A\n::error::*1*", "messages"`, 1)
	code, out := s.asked(r, []answer{taken}, []answer{{status: 200, body: body}}, "prod", "before_deployment")
	if code != 0 {
		t.Errorf("exit %d", code)
	}
	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "::") && !strings.HasPrefix(line, "::error title=Audit::") && !strings.HasPrefix(line, "::error file=rdk/a b.yaml,title=Audit::space") && !strings.HasPrefix(line, "::notice title=Audit::é") {
			t.Errorf("a command of the receiver's: %s", line)
		}
	}
	if n := strings.Count(out, "\n::"); n != 8 {
		t.Errorf("%d annotations, want 8:\n%s", n, out)
	}
	mustContain(t, "log", out, "::error title=Audit::a ::set-env name=X::y ::stop-commands::z # #[group]%250A::error::\n", strings.Repeat("é", 1000)+"...\n", "(reference A ::error::*1*)")
	mustNotContain(t, "log", out+s.summary(), "##[", "\x1b", "\r", "\u202e", "\u200b", strings.Repeat("é", 1001))
	summary := s.summary()
	mustContain(t, "summary", summary, `\<img src\=x\> \[link\]\(https\:\/\/evil\.example\) \`+"`code\\`"+` \@someone \| \*b\*`, `(reference A \:\:error\:\:\*1\*)`)
	if n := strings.Count(summary, "\n"); n != 12 {
		t.Errorf("the summary has %d lines, want 12:\n%s", n, summary)
	}
}

func TestManyMessagesOfAnAudit(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	var many []string
	for i := range 60 {
		many = append(many, fmt.Sprintf(`{"level": "%s", "text": "number %d"}`, []string{"notice", "error"}[i%2], i))
	}
	_, out := s.asked(r, []answer{taken}, []answer{decision(403, strings.Join(many, ","))}, "prod", "before_deployment")
	if e, n := strings.Count(out, "::error title=Audit::"), strings.Count(out, "::notice title=Audit::"); e != 8 || n != 8 {
		t.Errorf("%d errors and %d notices:\n%s", e, n, out)
	}
	mustContain(t, "log", out, "34 more messages are only in the summary of this run.", "10 more messages are left out.")
	if n := strings.Count(s.summary(), "\n- **"); n != 50 || strings.Count(s.summary(), "**error**") != 30 {
		t.Errorf("the summary has %d messages:\n%s", n, s.summary())
	}
	mustContain(t, "summary", s.summary(), "10 more messages are left out.")
}

// After a deployment there is nothing left to decide, and nothing can fail it.
func TestTheAuditReportAfterADeployment(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	for how, want := range map[string]string{
		"success success success": "succeeded", "failure failure failure": "failed", "success failure failure": "failed",
		"success failure success": "failed", "skipped failure success": "failed", "cancelled failure cancelled": "cancelled", "success success cancelled": "cancelled", "success  success": "failed",
	} {
		part := strings.Split(how, " ")
		s.set("RDK_APPLY="+part[0], "RDK_ACTION="+part[1], "RDK_JOB="+part[2])
		code, out := s.asked(r, []answer{deciding}, nil, "prod", "after_deployment") // it needs no Location
		if code != 0 || len(r.requests) != 1 || strings.Contains(out, "::") || !strings.Contains(r.requests[0].body, `"result":"`+want+`"`) || !strings.Contains(r.requests[0].body, `"approved_by":["some-login"]`) {
			t.Errorf("%s: exit %d, want %s:\n%s\n%+v", how, code, want, out, r.requests)
		}
	}
	for _, a := range []answer{{status: 403, body: decision(403, "").body}, {status: 500}, {status: 200}} {
		code, out := s.asked(r, []answer{a}, nil, "prod", "after_deployment")
		if code != 0 || strings.Count(out, "::warning::") != 1 || strings.Contains(out, "::error") || !strings.Contains(out, "did not arrive") {
			t.Errorf("%d: exit %d:\n%s", a.status, code, out)
		}
	}
	s.set("FAKE_GH_FAIL=1")
	code, out := s.asked(r, []answer{deciding}, nil, "prod", "after_deployment")
	if code != 0 || !strings.Contains(out, "::notice::GitHub did not say who approved") || strings.Contains(r.requests[0].body, "approved_by") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}
