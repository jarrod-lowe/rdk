package main

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// liveProject has live updates whose function has limits, others whose function has none, and
// functions that send, with limits and without.
var liveProject = map[string]string{
	"go.mod":          "module example.com/limited\n\ngo 1.26\n",
	"rdk/config.yaml": "kind: config\nname: demo\n",
	"rdk/people.yaml": `kind: user-pool
name: people
description: d
scopes: { api: Read }
clients:
  web: { description: d, return_to: ["https://app.example.com/callback"], log_out_to: ["https://app.example.com/"] }
`,
	"rdk/core.yaml": "kind: dynamodb-table\nname: core\ndescription: d\n",
	"rdk/live.yaml": `kind: live-updates
name: live
description: d
user_pool: people
scope: api
function: may-listen
channels:
  changes: { description: Threads that changed, values: [account], message: { type: Changes } }
  progress: { description: How far an import is, values: [account, import-id], message: { type: Progress } }
`,
	"rdk/may-listen.yaml": `kind: lambda
name: may-listen
description: d
connections: { core: [{ profile: read-only, rows: ["LOGIN#*"] }], live: [{ profile: address }] }
limits:
  own-login:
    description: The accounts of the caller
    values: { account: { from: rows, in: core, partition: "LOGIN#${token.iss}#${token.sub}", sort: "ACCT#${account}" } }
    allow: { core: [{ profile: read-only, rows: ["LOGIN#${account}#*"] }] }
`,
	"rdk/news.yaml": `kind: live-updates
name: news
description: d
user_pool: people
scope: api
function: anybody
channels:
  news-items: { description: News, values: [type], message: { type: Item } }
`,
	// The function that decides can send too, to its own and to others.
	"rdk/anybody.yaml": "kind: lambda\nname: anybody\ndescription: d\nconnections: { live: [{}], news: [{}] }\n",
	"rdk/sender.yaml":  "kind: lambda\nname: sender\ndescription: d\ninput: { type: In }\noutput: { type: Out }\nconnections: { live: [{ profile: send }] }\n",
	"rdk/limited.yaml": `kind: lambda
name: limited
description: d
input: { type: In }
output: { type: Out }
connections: { live: [{}], core: [{ rows: ["A#*"] }] }
limits:
  own-rows:
    description: The rows of one account
    values: { account: { from: input.account } }
    allow: { core: [{ rows: ["A#${account}#*"] }] }
`,
}

// listenEvent is a request to listen, as AppSync makes it.
func listenEvent(t *testing.T, person string, channel ...string) string {
	t.Helper()
	channel = append([]string{"demo-dev-live"}, channel...)
	b, err := json.Marshal(jsonMap{
		"identity": jsonMap{"claims": jsonMap{"token_use": "access", "iss": "i", "sub": person, "scope": "demo/api", "client_id": "c", "auth_time": 1767000000}, "sub": person, "issuer": "i"},
		"request":  jsonMap{"headers": jsonMap{"authorization": "alice's token"}},
		"info":     jsonMap{"channel": jsonMap{"path": "/" + strings.Join(channel, "/"), "segments": channel}, "channelNamespace": jsonMap{"name": "demo-dev-live"}, "operation": "SUBSCRIBE"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A whole project with live updates, from its definitions to a function that Lambda has started
// and that gets real requests. The user writes the methods, the types and nothing else.
func TestLiveUpdatesEndToEnd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the launcher is for Linux")
	}
	work := t.TempDir()
	writeFiles(t, work, liveProject)
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	defs, _, err := parse.Dir(store, apply.DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	get := []string{"get"}
	for _, r := range generate.GoRequires(defs) {
		get = append(get, r.Path+"@"+r.Version)
	}
	writeFiles(t, work, map[string]string{"handlers/limited/in_type.go": "package limited\n\ntype In struct {\n\tAccount string `json:\"account\"`\n}\n"})
	mustGo(t, work, nil, get...)
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...") // with the handlers as rdk seeds them
	mustGo(t, work, nil, "test", "./...")

	callers := `{"live": {"namespace": "demo-dev-live", "issuer": "i", "scope": "demo/api"}}`
	rows := map[string][]string{"LOGIN#i#alice": {"ACCT#one", "ACCT#two"}}
	start := func(inputs ...string) []string {
		t.Helper()
		bin := t.TempDir()
		mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/launcher")
		mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "function"), "./rdk-managed/lambda/may-listen")
		answers, _ := runCalledFunction(t, bin, callers, rows, inputs...)
		return answers
	}
	const refused = `{"error":"not allowed"}`
	// Nobody may listen before the methods are written.
	if got := start(listenEvent(t, "alice", "changes", "one")); got[0] != refused {
		t.Errorf("a method that nobody has written answers %s", got[0])
	}

	writeFiles(t, work, map[string]string{
		"handlers/live/changes_type.go": "package live\n\ntype Changes struct {\n\tThreads []string `json:\"threads\"`\n}\n",
		"handlers/may-listen/changes_channel.go": `package maylisten

import (
	"context"
	"errors"
	"os"
	"slices"

	"example.com/limited/rdk-managed/channels/may-listen"
	"example.com/limited/rdk-managed/lambda/may-listen/limits"
	"example.com/limited/rdk-managed/live"
)

func (h *Handler) Changes(ctx context.Context, l live.Listener[channels.ChangesChannel], caller limits.Limits) (live.Answer, error) {
	if l.Login.Issuer != "i" || l.Login.Client != "c" || l.Login.LoggedInAt.Year() != 2025 || os.Getenv("AWS_ACCESS_KEY_ID") != "" {
		return live.Allow, errors.New("the login is not as it should be")
	}
	if slices.Contains(caller.Accounts(), l.Channel.Account) {
		return live.Allow, nil
	}
	return live.Refuse, nil
}
`,
		"handlers/sender/handler.go": `package sender

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"

	"example.com/limited/rdk-managed/live-updates/live"
)

type Handler struct{ Live *live.Client }

func New(context.Context) (*Handler, error) { return &Handler{}, nil }

func NewWith(cfg aws.Config) (*Handler, error) {
	client, err := live.NewFromConfig(cfg)
	return &Handler{client}, err
}

func (h *Handler) Handle(ctx context.Context, in In) (Out, error) {
	return Out{}, h.Live.SendChanges(ctx, "one", live.Changes{Threads: []string{"t1"}})
}
`,
		"handlers/sender/handler_test.go": `package sender

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func TestSends(t *testing.T) {
	var got string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		_, _ = io.WriteString(w, "{\"failed\": [], \"successful\": [{}]}")
	}))
	defer server.Close()
	t.Setenv("LIVE_HOST", strings.TrimPrefix(server.URL, "https://"))
	t.Setenv("LIVE_CHANNELS", "/demo-dev-live")
	t.Setenv("AWS_REGION", "ap-southeast-2")
	h, err := NewWith(aws.Config{HTTPClient: server.Client(), Credentials: aws.CredentialsProviderFunc(credentials)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Handle(t.Context(), In{}); err != nil {
		t.Fatal(err)
	}
	if want := "{\"channel\":\"/demo-dev-live/changes/one\",\"events\":[\"{\\\"threads\\\":[\\\"t1\\\"]}\"]}"; got != want {
		t.Errorf("AWS got %s, want %s", got, want)
	}
}
`,
		"handlers/sender/credentials_test.go": `package sender

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func credentials(context.Context) (aws.Credentials, error) {
	return aws.Credentials{AccessKeyID: "k", SecretAccessKey: "s"}, nil
}
`,
		"handlers/limited/handler.go": `package limited

import (
	"context"

	"example.com/limited/rdk-managed/lambda/limited/limits"
	"example.com/limited/rdk-managed/live-updates/live"
)

type Handler struct{}

func New(context.Context) (*Handler, error) { return &Handler{}, nil }

func (h *Handler) Handle(ctx context.Context, in In, caller limits.Limits) (Out, error) {
	cfg, err := caller.OwnRows(ctx)
	if err != nil {
		return Out{}, err
	}
	client, err := live.NewFromConfig(cfg)
	if err != nil {
		return Out{}, err
	}
	return Out{}, client.SendProgress(ctx, in.Account, "import-1", live.Progress{})
}
`,
	})
	mustGo(t, work, nil, "mod", "tidy", "-diff")
	mustGo(t, work, nil, "test", "-race", "./...")
	mustGo(t, work, nil, "run", "./rdk-managed/build")

	id := strings.Replace(listenEvent(t, "alice", "changes", "one"), `"access"`, `"id"`, 1)
	got := start(
		listenEvent(t, "alice", "changes", "one"), listenEvent(t, "alice", "changes", "two"), // hers
		listenEvent(t, "alice", "changes", "three"), listenEvent(t, "bob", "changes", "one"), // not theirs
		listenEvent(t, "alice", "changes", "*"), listenEvent(t, "alice", "*"), listenEvent(t, "al#ice", "changes", "one"),
		listenEvent(t, "alice", "progress", "one", "x"), listenEvent(t, "alice", "changes", "one", "x"), id)
	for i, answer := range got {
		want := refused
		if i < 2 {
			want = "null"
		}
		if answer != want {
			t.Errorf("request %d gets %s, want %s", i, answer, want)
		}
	}
}
