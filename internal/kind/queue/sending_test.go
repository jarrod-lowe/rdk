package queue

import (
	"go/parser"
	"go/token"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

// sent is an emitter that keeps the files. A function's sending seeds nothing.
type sent map[string]string

func (f sent) Managed(p string, b []byte) error        { f[p] = string(b); return nil }
func (f sent) Shared(p string, b []byte) error         { return f.Managed(p, b) }
func (f sent) Seed(p string, b []byte) error           { return f.Managed("seed of "+p, b) }
func (f sent) SeedExecutable(p string, b []byte) error { return f.Seed(p, b) }
func (f sent) SeedDir(p string, _ map[string][]byte) error {
	return f.Managed("seeds in "+p, nil)
}

func sends(queue string, schemas ...string) emit.Connected {
	settings := map[string]any{"profile": "send"}
	if schemas != nil {
		settings["schemas"] = schemas
	}
	return emit.Connected{Target: queue, Kind: "queue", Settings: settings, Attrs: map[string]any{"description": "Jobs of\n" + queue}}
}

func sendingOf(t *testing.T, limited bool, targets ...emit.Connected) sent {
	t.Helper()
	out := sent{}
	if err := New().GenerateForConsumer("note-keeper", targets, emit.Context{ModulePath: "example.com/x", Limited: map[string]bool{"note-keeper": limited}}, out); err != nil {
		t.Fatal(err)
	}
	for name, text := range out {
		if _, err := parser.ParseFile(token.NewFileSet(), name, text, parser.AllErrors); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	return out
}

func TestTheClientOfAQueue(t *testing.T) {
	for name, limited := range map[string]bool{"its own credentials": false, "limits": true} {
		// The queue other names no schema, and work is there twice.
		out := sendingOf(t, limited, sends("work", "index-job", "remove-job"), sends("other"), sends("my-sweeps", "daily-sweep"), sends("work", "remove-job", "add-job"))
		if got := slices.Sorted(maps.Keys(out)); !slices.Equal(got, []string{"lambda/note-keeper/send/my-sweeps/client.go", "lambda/note-keeper/send/work/client.go", "sender/sender.go"}) {
			t.Errorf("%s: %v", name, got)
		}
		text := out["lambda/note-keeper/send/work/client.go"]
		made := map[bool]string{false: "func NewFromConfig(cfg aws.Config) (*Client, error)", true: "func New() (*Client, error)"}[limited]
		for _, want := range []string{
			"package work\n", made, `"WORK"`, `"example.com/x/rdk-managed/schemas"`, "Jobs of work",
			"func (c *Client) SendIndexJob(ctx context.Context, message schemas.IndexJob) error {\n\tmessage, err := schemas.NewIndexJob(message)\n",
			"message schemas.RemoveJob)", "message schemas.AddJob)",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q is not in\n%s", name, want, text)
			}
		}
		if strings.Count(text, ") SendRemoveJob(") != 1 {
			t.Errorf("%s: a schema that is named twice has not one method", name)
		}
		if strings.Contains(text, "lambdalimits") != limited || strings.Contains(text, "aws-sdk-go-v2") == limited {
			t.Errorf("%s: %s", name, text)
		}
		if other := out["lambda/note-keeper/send/my-sweeps/client.go"]; !strings.Contains(other, "package mysweeps\n") || !strings.Contains(other, `"MY_SWEEPS"`) || strings.Contains(other, "IndexJob") {
			t.Errorf("%s: %s", name, other)
		}
		if b, err := sendFS.ReadFile("sendruntime/sender.go"); err != nil || out["sender/sender.go"] != string(b) {
			t.Error("the runtime is not shipped as it is")
		}
	}
}

func TestNoSchemasNoClient(t *testing.T) {
	if out := sendingOf(t, false, sends("work")); len(out) > 0 {
		t.Errorf("a connection that names no schema gives %v", slices.Collect(maps.Keys(out)))
	}
	for name, tt := range map[string]struct {
		settings map[string]any
		want     bool
	}{
		"as it is written": {map[string]any{"schemas": []any{"index-job"}}, true},
		"as it is checked": {map[string]any{"schemas": []string{"index-job"}}, true},
		"none":             {map[string]any{"profile": "send"}, false},
		"an empty list":    {map[string]any{"schemas": []any{}}, false},
	} {
		if got := New().HasCodeForConsumer(tt.settings); got != tt.want {
			t.Errorf("%s: %t", name, got)
		}
	}
	if err := New().GenerateForConsumer("f", []emit.Connected{sends("work", "a")}, emit.Context{}, sent{}); err == nil {
		t.Error("code without a module path")
	}
	for _, r := range New().ConsumerGoRequires() {
		if r.Version == "" {
			t.Errorf("no version for %s", r.Path)
		}
	}
}

// A queue cannot be renamed without losing its messages, so a name that Go cannot have for a package has to work.
func TestAQueueWhoseNameIsNoPackage(t *testing.T) {
	for name, want := range map[string][2]string{
		"go": {"go_queue", "goqueue"}, "fall-through": {"fall-through_queue", "fallthroughqueue"}, "main": {"main_queue", "mainqueue"}, "init": {"init_queue", "initqueue"},
		"internal": {"internal_queue", "internalqueue"}, "vendor": {"vendor_queue", "vendorqueue"}, "schemas": {"schemas", "schemas"},
	} {
		text := sendingOf(t, false, sends(name, "a"))[path.Join("lambda/note-keeper/send", want[0], "client.go")]
		f, err := parser.ParseFile(token.NewFileSet(), "client.go", text, parser.PackageClauseOnly)
		if err != nil || f.Name.Name != want[1] {
			t.Errorf("%s: %v, %s", name, err, text)
		}
	}
}
