package dynamodbtable

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/sending"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/testfile"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

func text(s string) []any { return []any{s} }

// to is a connection for an event about the rows of one kind.
func to(bus string, entry int, event string, more map[string]any) emit.Connected {
	settings := map[string]any{"event": event, "on": []string{"added"}, "filter": map[string]any{"new": map[string]any{"kind": text(event)}},
		"reshape": map[string]any{"id": "${new.id}"}}
	for k, v := range more {
		if settings[k] = v; v == nil {
			delete(settings, k)
		}
	}
	return emit.Connected{Target: bus, Kind: eventbus.Name, Entry: entry, Settings: settings}
}

func orders(connections ...emit.Connected) map[string]any {
	in := attrs("PK", "SK", "ttl")
	in["name"], in["description"] = "orders", "d"
	return New().WithConnections(in, connections)
}

func TestATableThatSendsNothingIsAsBefore(t *testing.T) {
	k := New()
	wrong := to("events", 0, "a", map[string]any{"reshape": map[string]any{"a": "${old.x}"}}) // the resolver reports it
	for name, in := range map[string]map[string]any{"no connection": orders(), "one with something wrong": orders(wrong), "another kind": orders(emit.Connected{Target: "x", Kind: "s3-bucket"})} {
		inputs, err := k.ModuleCall(in)
		if err != nil || len(inputs) != 4 || k.MakesAlarms(in) || k.MakesRole(in) || k.EntryNames(in) != nil || k.EntryUses(in) != nil || k.CheckReceived(in, nil, nil) != nil {
			t.Errorf("%s: %v, %v", name, inputs, err)
		}
		if err := k.Generate(in, emit.Context{}, nil); err != nil { // the emitter is nil, so it emits nothing
			t.Error(err)
		}
		if needs, err := k.NameNeeds(in, naming.Environment{Account: "1", Region: "r"}); err != nil || len(needs) != 1 {
			t.Errorf("%s: %v, %v", name, needs, err)
		}
	}
}

func TestTheRelaysInputs(t *testing.T) {
	k := New()
	in := orders(to("events", 0, "b", nil), to("events", 1, "a", map[string]any{"filter": map[string]any{"new": map[string]any{"kind": text("${x} %{y} <&>")}}}))
	inputs, err := k.ModuleCall(in)
	if err != nil {
		t.Fatal(err)
	}
	pattern := func(kind string) string {
		return `{"dynamodb":{"NewImage":{"PK":{"S":[{"exists":true}]},"kind":{"S":["` + kind + `"]}},"OldImage":{"PK":{"S":[{"exists":false}]}}}}`
	}
	want := map[string]any{"events": []string{"events/a", "events/b"}, "filters": []string{pattern("$${x} %%{y} <&>"), pattern("b")}, "zip_path": "${path.module}/../../.rdk/build/orders.zip"}
	if diff := cmp.Diff(want, inputs["relay"]); diff != "" {
		t.Error(diff)
	}
	if _, leaks := inputs[sentAttr]; leaks || len(inputs) != 5 {
		t.Errorf("the module gets %v", inputs)
	}
	if !k.MakesAlarms(in) || !k.MakesRole(in) {
		t.Error("it has no alarms or no role")
	}
}

func TestTheNamesOfTheRelay(t *testing.T) {
	k := New()
	in := orders(to("events", 0, "a", nil))
	needs, err := k.NameNeeds(in, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	names := map[string]bool{}
	for _, n := range needs[1:] {
		got = append(got, strings.TrimPrefix(n.Input, relayNames+"/"))
		if key := n.Namespace + n.Qualifier; names[key] || n.Qualifier == "" {
			t.Errorf("%s has the name of another", n.Input)
		} else {
			names[key] = true
		}
	}
	slices.Sort(got)
	want := k.EntryNames(in)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Error(diff)
	}
	b, err := fs.ReadFile(k.ModuleFS(), "relay.tf")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`var\.relay_names\.([a-z_]+)`).FindAllStringSubmatch(string(b), -1) {
		used[m[1]] = true
	}
	for _, name := range want {
		if !used[name] {
			t.Errorf("the module does not use the name %s", name)
		}
		delete(used, name)
	}
	if len(used) > 0 {
		t.Errorf("the module uses names that nobody gives it: %v", used)
	}
}

func TestWhatIsWrongWithATablesEventsTogether(t *testing.T) {
	var many []emit.Connected
	for i := range 80 {
		many = append(many, to("events", i, fmt.Sprintf("%s-%02d", strings.Repeat("x", 40), i), nil))
	}
	wide := map[string]any{}
	for i := range 11 {
		wide[fmt.Sprint("f", i)] = []any{map[string]any{"has_item": "a"}}
	}
	for name, c := range map[string]struct {
		in                map[string]any
		code, field, says string
	}{
		"nothing": {orders(to("events", 0, "a", nil), to("other", 0, "a", map[string]any{"alarm_policy": "x"}), to("other", 1, "c", map[string]any{"alarm_policy": "x"})), "", "", ""},
		"no filter": {orders(to("events", 0, "a", nil), to("events", 1, "b", map[string]any{"filter": nil, "on": []string{"added", "changed"}})),
			diag.CodeEventWithoutFilter, "connections.events[1].filter", "added or changed"},
		"a long filter": {orders(to("events", 0, "a", map[string]any{"filter": map[string]any{"new": map[string]any{"x": text(strings.Repeat("x", 4096))}}})),
			diag.CodeEventFilterTooLarge, "connections.events[0].filter", "the limit is 4096"},
		"a filter with many combinations": {orders(to("events", 0, "a", map[string]any{"filter": map[string]any{"new": wide}})),
			diag.CodeEventFilterTooLarge, "connections.events[0].filter", "1000 combinations"},
		"limits of alarms that differ": {orders(to("events", 0, "a", map[string]any{"alarm_policy": "x"}), to("events", 1, "b", map[string]any{"alarm_policy": "y"})),
			diag.CodeEventPoliciesDiffer, "connections.events[1].alarm_policy", `"y"`},
		"too many events": {orders(many...), diag.CodeEventRelayTooLarge, "connections", "80 events"},
	} {
		got := New().CheckReceived(c.in, nil, nil)
		if c.code == "" {
			if len(got) > 0 {
				t.Errorf("%s: %+v", name, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Code != c.code || got[0].Field != c.field || !strings.Contains(got[0].Summary, c.says) || got[0].Hint == "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestConnectionInputs(t *testing.T) {
	policy := func(source, action, arn string) offer.Rendered {
		r, err := offer.Policy("Allow", []string{action}, []offer.Value{offer.Literal(arn)}).Render(func(o, _ string) string { return o })
		if err != nil {
			t.Fatal(err)
		}
		return r.WithSource(source)
	}
	got, err := New().ConnectionInputs([]offer.Rendered{policy("a", "events:PutRawEvents", "arn:a"), policy("a", "events:PutRawEvents", "arn:a"), policy("b", "events:PutRawEvents", "arn:b")})
	if want := map[string]any{"buses": map[string]any{"a": "arn:a", "b": "arn:b"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	got, err = New().ConnectionInputs([]offer.Rendered{policy("a", "events:PutRawEvents", "arn:a"), policy("a", "kms:Decrypt", "arn:key"), policy("b", "events:PutRawEvents", "arn:b")})
	if want := map[string]any{"buses": map[string]any{"a": "arn:a", "b": "arn:b"}, "bus_keys": map[string]any{"a": "arn:key"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	if _, err := New().ConnectionInputs([]offer.Rendered{policy("a", "s3:GetObject", "arn:a")}); err == nil {
		t.Error("it takes leave that the relay's role would not get")
	}
}

// rdk's own values are in three places: the schema of the bus's connections, the module, and the relay.
func TestTheModuleHasRdksOwnValuesForEvents(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	module := strings.Join(strings.Fields(string(b)), " ")
	for _, f := range append(eventbus.RetryPolicy().Entry, eventbus.SenderAlarms().Entry...) {
		if want := fmt.Sprintf("%s = optional(number, %v)", f.Name, f.RdkDefault); !strings.Contains(module, want) {
			t.Errorf("the module does not have %s", want)
		}
	}
	if got := eventbus.RetryPolicy().Entry[0].RdkDefault; got != sending.DefaultKeepTrying {
		t.Errorf("the relay tries for %d minutes, and the schema says %v", sending.DefaultKeepTrying, got)
	}
}

// files takes what the kind gives a project's rdk-managed/, in a directory.
type files struct {
	emit.Emitter
	dir string
}

func (f files) Shared(name string, content []byte) error {
	file := filepath.Join(f.dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return testfile.Write(file, content, 0o644)
}

func (f files) Managed(name string, content []byte) error { return f.Shared(name, content) }

// The relay is a module of its own in a project, with all that it needs and no more. go.sum has every
// package's hash, or this could not be built.
func TestTheRelayIsAWholeModule(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := New().Generate(orders(to("events", 0, "a", nil)), emit.Context{}, files{dir: dir}); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, RelayDir)
	var settings map[string]any
	if b, err := os.ReadFile(filepath.Join(dir, "tables", "orders.json")); err != nil || json.Unmarshal(b, &settings) != nil || settings["partition_key"] != "PK" {
		t.Errorf("the settings are %s (%v)", b, err)
	}
	if tests, _ := filepath.Glob(filepath.Join(dir, "*", "*_test.go")); len(tests) > 0 {
		t.Errorf("a project gets rdk's own tests: %v", tests)
	}
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	goMod, goSum := read("go.mod"), read("go.sum")
	run := func(goflags string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOFLAGS="+goflags)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
	}
	run("-mod=readonly", "build", "-o", filepath.Join(t.TempDir(), "x"), ".")
	run("", "mod", "tidy")
	if diff := cmp.Diff(goMod, read("go.mod")); diff != "" {
		t.Errorf("go mod tidy changes go.mod, so relayDirect or relayIndirect is not right (-rdk's +tidy's):\n%s", diff)
	}
	if diff := cmp.Diff(goSum, read("go.sum")); diff != "" {
		t.Errorf("go mod tidy changes go.sum, so relayTestSums is not right (-rdk's +tidy's):\n%s", diff)
	}
}
