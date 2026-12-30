package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type jsonMap = map[string]any

const (
	issuer = "https://issuer.example.com/pool"
	told   = `{"live": {"namespace": "demo-dev-live", "issuer": "` + issuer + `", "scope": "demo/api"}}`
)

// event is a request that is let in, before change.
func event(t *testing.T, change func(claims, info, channel jsonMap)) []byte {
	t.Helper()
	claims := jsonMap{"token_use": "access", "iss": issuer, "sub": "person-1", "scope": "openid demo/api", "client_id": "app", "auth_time": 1767000000, "cognito:groups": []string{"x"}}
	channel := jsonMap{"path": "/demo-dev-live/changes/alice", "segments": []string{"demo-dev-live", "changes", "alice"}}
	info := jsonMap{"channel": channel, "channelNamespace": jsonMap{"name": "demo-dev-live"}, "operation": "SUBSCRIBE"}
	if change != nil {
		change(claims, info, channel)
	}
	b, err := json.Marshal(jsonMap{"identity": jsonMap{"claims": claims, "sub": claims["sub"], "issuer": claims["iss"]}, "info": info,
		"request": jsonMap{"headers": jsonMap{"authorization": "secret-token"}}, "events": nil})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type changes struct{ Account string }

func changesOf(v []string) changes { return changes{v[0]} }

// captureLog is what the test logs.
func captureLog(t *testing.T) *bytes.Buffer {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &log
}

// ask is what the function answers to an event, as AWS gets it.
func ask(t *testing.T, route Route, event []byte) (string, error) {
	t.Helper()
	t.Setenv(CallersVariable, told)
	d, err := New("live", map[string]Route{"changes": route})
	if err != nil {
		t.Fatal(err)
	}
	var request Request
	if err := json.Unmarshal(event, &request); err != nil {
		t.Fatal(err)
	}
	response, failed := d.Handle(t.Context(), request)
	b, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), failed
}

func TestSomeoneWhoMayListen(t *testing.T) {
	captureLog(t)
	var got Listener[changes]
	answer, err := ask(t, To(1, changesOf, func(_ context.Context, l Listener[changes]) (Answer, error) {
		got = l
		return Allow, nil
	}), event(t, nil))
	if answer != "null" || err != nil {
		t.Fatalf("the answer is %s, %v", answer, err)
	}
	if want := (Listener[changes]{Login{issuer, "person-1", "app", time.Unix(1767000000, 0).UTC()}, changes{"alice"}}); got != want {
		t.Errorf("the method got %+v, want %+v", got, want)
	}
}

// Whatever is not exactly right is refused, before the method is called, and nothing of it is in
// the log.
func TestWhoIsRefusedBeforeTheMethod(t *testing.T) {
	path := func(segments ...string) func(_, _, channel jsonMap) {
		return func(_, _, channel jsonMap) {
			channel["path"], channel["segments"] = "/"+strings.Join(segments, "/"), segments
		}
	}
	claim := func(name string, v any) func(claims, _, _ jsonMap) {
		return func(claims, _, _ jsonMap) {
			if claims[name] = v; v == nil {
				delete(claims, name)
			}
		}
	}
	for name, change := range map[string]func(claims, info, channel jsonMap){
		"an ID token":              claim("token_use", "id"),
		"a token of no known use":  claim("token_use", nil),
		"another pool":             claim("iss", issuer+"2"),
		"no pool":                  claim("iss", nil),
		"nobody":                   claim("sub", ""),
		"no person":                claim("sub", nil),
		"no scope":                 claim("scope", nil),
		"another scope":            claim("scope", "demo/api2 xdemo/api"),
		"a scope that is a list":   claim("scope", []string{"demo/api"}),
		"everything":               path("demo-dev-live", "*"),
		"every account":            path("demo-dev-live", "changes", "*"),
		"a part of a wildcard":     path("demo-dev-live", "changes", "al*"),
		"another namespace":        path("demo-prod-live", "changes", "alice"),
		"the namespace alone":      path("demo-dev-live"),
		"no value":                 path("demo-dev-live", "changes"),
		"one value too many":       path("demo-dev-live", "changes", "alice", "more"),
		"an empty value":           path("demo-dev-live", "changes", ""),
		"a value with a space":     path("demo-dev-live", "changes", "al ice"),
		"a value with a new line":  path("demo-dev-live", "changes", "alice\n"),
		"a channel in other case":  path("demo-dev-live", "Changes", "alice"),
		"a channel that is not":    path("demo-dev-live", "secrets", "alice"),
		"a value that is too long": path("demo-dev-live", "changes", strings.Repeat("a", 51)),
		"a path of another":        func(_, _, channel jsonMap) { channel["path"] = "/demo-dev-live/changes/bob" },
		"a wildcard in the path":   func(_, _, channel jsonMap) { channel["path"] = "/demo-dev-live/changes/*" },
		"no segments":              func(_, _, channel jsonMap) { delete(channel, "segments") },
		"another namespace's name": func(_, info, _ jsonMap) { info["channelNamespace"] = jsonMap{"name": "other"} },
		"sending":                  func(_, info, _ jsonMap) { info["operation"] = "PUBLISH" },
		"no operation":             func(_, info, _ jsonMap) { delete(info, "operation") },
		"an event of another form": func(_, info, _ jsonMap) { info["channel"] = "alice" },
	} {
		t.Run(name, func(t *testing.T) {
			log := captureLog(t)
			answer, err := ask(t, To(1, changesOf, func(context.Context, Listener[changes]) (Answer, error) {
				t.Error("the method is called")
				return Allow, nil
			}), event(t, change))
			if answer != refusal || err != nil {
				t.Errorf("the answer is %s, %v", answer, err)
			}
			if !strings.Contains(log.String(), `"level":"WARN"`) || !strings.Contains(log.String(), `"reason":"`) {
				t.Errorf("the log is %s", log)
			}
			for _, secret := range []string{"person-1", "alice", "bob", "secret-token", issuer} {
				if strings.Contains(log.String(), secret) {
					t.Errorf("the log has %q: %s", secret, log)
				}
			}
		})
	}
}

// AWS takes these for the same channel, so the function does too.
func TestOtherWaysToWriteTheChannel(t *testing.T) {
	captureLog(t)
	for _, path := range []string{"demo-dev-live/changes/alice", "/demo-dev-live/changes/alice/", "/demo-dev-live/changes/alice "} {
		answer, err := ask(t, To(1, changesOf, func(_ context.Context, l Listener[changes]) (Answer, error) {
			if l.Channel.Account != "alice" {
				t.Errorf("%q is the account %q", path, l.Channel.Account)
			}
			return Allow, nil
		}), event(t, func(_, _, channel jsonMap) { channel["path"] = path }))
		if answer != "null" || err != nil {
			t.Errorf("%q: %s, %v", path, answer, err)
		}
	}
}

func TestOnlyAllowAllows(t *testing.T) {
	log := captureLog(t)
	var forgotten Answer
	for _, c := range []struct {
		name   string
		answer Answer
		err    error
		panics bool
		failed bool
	}{
		{name: "refuse", answer: Refuse},
		{name: "forgotten", answer: forgotten},
		{name: "no such answer", answer: 2},
		{name: "negative", answer: -1},
		{name: "an error", answer: Refuse, err: errors.New("the table is gone"), failed: true},
		{name: "allow with an error", answer: Allow, err: errors.New("the table is gone"), failed: true},
		{name: "panic", answer: Allow, panics: true, failed: true},
	} {
		answer, err := ask(t, To(1, changesOf, func(context.Context, Listener[changes]) (Answer, error) {
			if c.panics {
				panic("oh no")
			}
			return c.answer, c.err
		}), event(t, nil))
		// AWS refuses when the function has an error. The error has nothing of the cause, as
		// nobody knows who gets to see it.
		if answer != refusal || (err != nil) != c.failed || err != nil && !errors.Is(err, errFailed) {
			t.Errorf("%s: %s, %v", c.name, answer, err)
		}
	}
	for _, want := range []string{"the table is gone", "oh no", `"channel_name":"changes"`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the log does not have %q: %s", want, log)
		}
	}
}

func TestLimits(t *testing.T) {
	log := captureLog(t)
	refused := errors.New("the caller is refused")
	for _, c := range []struct {
		name            string
		read, method    error
		called, allowed bool
		failed          bool
	}{
		{"well", nil, nil, true, true, false},
		{"no value for the limits", fmt.Errorf("limit x: %w", refused), nil, false, false, false},
		{"broken limits", errors.New("no table"), nil, false, false, true},
		{"an id that is not theirs", nil, fmt.Errorf("limit x: %w", refused), true, false, false},
		{"a broken method", nil, errors.New("no table"), true, false, true},
	} {
		called := false
		answer, err := ask(t, Limited(func(_ context.Context, r Request) (string, error) { return r.TokenClaim("sub"), c.read }, refused, 1, changesOf,
			func(_ context.Context, l Listener[changes], limits string) (Answer, error) {
				if called = true; limits != "person-1" {
					t.Errorf("%s: the limits are %q", c.name, limits)
				}
				return Allow, c.method
			}), event(t, nil))
		if called != c.called || (answer == "null") != c.allowed || (err != nil) != c.failed {
			t.Errorf("%s: called %v, %s, %v", c.name, called, answer, err)
		}
	}
	if strings.Contains(log.String(), "person-1") {
		t.Errorf("the log has the person: %s", log)
	}
}

func TestTheFunctionDoesNotStartWithoutWhatItHasToKnow(t *testing.T) {
	for _, text := range []string{"", "{}", `{"live": {}}`, `{"other": {"namespace": "a", "issuer": "b", "scope": "c"}}`, `{"live": {"namespace": "a", "issuer": "b"}}`, `{"live": {"namespace": "a", "scope": "b"}}`, `{"live": {"issuer": "a", "scope": "b"}}`, `{"live": {"namespace": "a", "issuer": "b", "scope": "c d"}}`} {
		t.Setenv(CallersVariable, text)
		if _, err := New("live", nil); err == nil {
			t.Errorf("it starts with %q", text)
		}
	}
}

// The event has the token, so nothing prints a request.
func TestARequestShowsNothing(t *testing.T) {
	var r Request
	if err := json.Unmarshal(event(t, nil), &r); err != nil {
		t.Fatal(err)
	}
	j, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{fmt.Sprint(r), fmt.Sprintf("%+v", r), fmt.Sprintf("%#v", r), fmt.Sprintf("%v", &r), string(j)} {
		if strings.Contains(text, "person-1") || strings.Contains(text, "alice") || !strings.Contains(text, "a request to listen") {
			t.Errorf("it shows %s", text)
		}
	}
	if got := r.TokenClaim("auth_time"); got != "1767000000" {
		t.Errorf("a number is %q", got)
	}
	if got := r.TokenClaim("cognito:groups"); got != "" {
		t.Errorf("a list is %q", got)
	}
	if err := json.Unmarshal(event(t, func(claims, _, _ jsonMap) { claims["token_use"] = "id" }), &r); err != nil || r.TokenClaim("sub") != "" {
		t.Errorf("an ID token gives %q, %v", r.TokenClaim("sub"), err)
	}
	// A request that is used again keeps nothing of the last one.
	if err := json.Unmarshal([]byte(`"x"`), &r); err != nil || r.unusable == "" || r.claims != nil {
		t.Errorf("a wrong event gives %+v, %v", r.unusable, err)
	}
}
