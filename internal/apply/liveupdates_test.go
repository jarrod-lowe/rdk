package apply

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const liveYAML = `kind: live-updates
name: live
description: d
user_pool: people
scope: api
function: may-listen
channels:
  changes: { description: d, values: [account], message: { type: Changes } }
`

func liveFiles(more map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/people.yaml": poolYAML, "rdk/live.yaml": liveYAML, "rdk/may-listen.yaml": behindAnAPI("may-listen")}
	maps.Copy(files, more)
	return files
}

func TestLiveUpdates(t *testing.T) {
	m := repoOf(t, liveFiles(map[string]string{
		"rdk/sender.yaml": lambdaYAMLNamed("sender") + "connections: { live: [{}] }\n",
		"rdk/page.yaml":   lambdaYAMLNamed("page") + "connections: { live: [{ profile: address }] }\n",
	}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(moduleInputs(t, m.ReadFile, "may-listen")["callers"]); got != "map[live:${module.live.for_function}]" {
		t.Error(got)
	}
	for name, sends := range map[string]bool{"sender": true, "page": false} {
		got := fmt.Sprint(moduleInputs(t, m.ReadFile, name))
		for _, want := range []string{"LIVE_URL:${module.live.url}", "LIVE_HOST:${module.live.host}", "LIVE_CHANNELS:${module.live.channels}"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s has no %s: %s", name, want, got)
			}
		}
		if strings.Contains(got, "module.live.policy") != sends {
			t.Errorf("%s may send: %v: %s", name, !sends, got)
		}
	}
	for name, wants := range map[string][]string{
		"handlers/may-listen/changes_channel.go":      {"func (h *Handler) Changes(ctx context.Context, l live.Listener[channels.ChangesChannel]) (live.Answer, error)", "return live.Refuse, nil"},
		"handlers/may-listen/handler.go":              {"a method for each of its channels"},
		"handlers/live/changes_type.go":               {"package live", "type Changes struct{}"},
		"rdk-managed/channels/may-listen/channels.go": {"Account string", `"changes": live.To(1,`},
		"rdk-managed/live-updates/live/client.go":     {"SendChanges(ctx context.Context, account string, message Changes) error"},
		"rdk-managed/lambda/may-listen/main.go":       {"live.Request, live.Response"},
		"rdk-managed/live/live.go":                    {"package live"},
	} {
		b, err := m.ReadFile(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s has no %s:\n%s", name, want, b)
			}
		}
	}
	if ds := again(t, m, nil); len(ds) > 0 { // handlers/live is nobody's leftover
		t.Errorf("%+v", ds)
	}
}

func TestMistakesWithLiveUpdates(t *testing.T) {
	change := func(old, new string) map[string]string {
		return map[string]string{"rdk/live.yaml": strings.Replace(liveYAML, old, new, 1)}
	}
	limited := func(from string) map[string]string {
		return map[string]string{"rdk/photos.yaml": photosYAML, "rdk/may-listen.yaml": strings.Replace(limitedMail(from), "name: mail", "name: may-listen", 1)}
	}
	long := strings.Repeat("a", 45)
	for name, tt := range map[string]struct {
		files                   map[string]string
		code, file, field, hint string
	}{
		"no such pool":         {change("user_pool: people", "user_pool: poeple"), diag.CodeAPIUserPoolUnknown, "live.yaml", "user_pool", `"people"`},
		"a pool that is none":  {change("user_pool: people", "user_pool: may-listen"), diag.CodeAPIUserPoolUnknown, "live.yaml", "user_pool", "people"},
		"no such scope":        {change("scope: api", "scope: apy"), diag.CodePoolScopeUnknown, "live.yaml", "scope", "api"},
		"a scope of no client": {change("scope: api", "scope: spare"), diag.CodeAPIScopeNoClient, "live.yaml", "scope", "a client"},
		"no such function":     {change("function: may-listen", "function: may-lisen"), diag.CodeLiveUpdatesFunctionUnknown, "live.yaml", "function", `"may-listen"`},
		"no function":          {change("function: may-listen\n", ""), diag.CodeMissingField, "live.yaml", "function", ""},
		"a function's input":   {map[string]string{"rdk/may-listen.yaml": behindAnAPI("may-listen") + "input: { type: In }\n"}, diag.CodeLiveUpdatesFunctionTypes, "may-listen.yaml", "input", "who may listen"},
		"two for one function": {map[string]string{"rdk/more.yaml": strings.Replace(liveYAML, "name: live", "name: more", 1)}, diag.CodeLiveUpdatesFunctionShared, "more.yaml", "function", "one definition"},
		"a queue as well":      {map[string]string{"rdk/jobs.yaml": queueYAML("jobs", "may-listen", "Job")}, diag.CodeFunctionCallersMixed, "", "", "a function of its own"},
		"four values":          {change("[account]", "[a, b, c, d]"), diag.CodeListTooLong, "live.yaml", "", ""},
		"a value of two":       {change("[account]", "[account, account]"), "", "live.yaml", "", ""},
		"an AWS type":          {change("{ type: Changes }", "{ aws: S3Event }"), "", "live.yaml", "", ""},
		"a role's limit":       {limited("caller.role"), diag.CodeLimitInputMismatch, "may-listen.yaml", "limits.own.values.user.from", "token.sub"},
		"a limit of the input": {limited("input.account"), diag.CodeLimitInputMismatch, "may-listen.yaml", "limits.own.values.user.from", "token.sub"},
		"a limit of a path":    {limited("path.id"), diag.CodeLimitInputMismatch, "may-listen.yaml", "limits.own.values.user.from", "token.sub"},
		"a long name": {map[string]string{"rdk/dev.yaml": envYAML("dev", "dev", "dev"), "rdk/live.yaml": strings.Replace(liveYAML, "name: live", "name: "+long, 1)},
			diag.CodeNameNotPossible, "", "", ""},
	} {
		_, err := Run(repoOf(t, liveFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || tt.code != "" && d.Code != tt.code || tt.file != "" && d.File != tt.file || tt.field != "" && d.Field != tt.field || !strings.Contains(d.Hint, tt.hint) || d.Hint == "" {
			t.Errorf("%s: %+v", name, err)
		}
	}
	if _, err := Run(repoOf(t, liveFiles(limited("token.sub"))), "v"); err != nil {
		t.Errorf("a limit of the token: %v", err)
	}
}

// What becomes of the user's files when channels and live updates come, go and get other names.
func TestHandlersOfLiveUpdates(t *testing.T) {
	m := repoOf(t, liveFiles(nil))
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Fatalf("a new project: %+v", ds)
	}
	// A type that the user has moved is not made again.
	m.Files()["handlers/live/types.go"] = m.Files()["handlers/live/changes_type.go"]
	delete(m.Files(), "handlers/live/changes_type.go")
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Fatalf("a moved type: %+v", ds)
	}
	if _, err := m.ReadFile("handlers/live/changes_type.go"); err == nil {
		t.Error("the type is there twice")
	}
	ds := again(t, m, map[string]string{"rdk/live.yaml": strings.Replace(liveYAML, "  changes:", "  threads:", 1)})
	wantOutdated(t, ds, "handlers/may-listen/changes_channel.go", "channels.ChangesChannel", "*_channel.go")

	delete(m.Files(), "rdk/live.yaml")
	ds = again(t, m, map[string]string{"rdk/may-listen.yaml": behindAnAPI("may-listen") + "input: { type: In }\noutput: { type: Out }\n"})
	wantOutdated(t, ds, "handlers/may-listen/changes_channel.go", "imports rdk-managed/channels/may-listen, which rdk does not generate any more", "needs the method Handle")
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(res.Warnings, func(d diag.Diagnostic) bool { return d.Code == diag.CodeOrphanedHandler && d.File == "handlers/live/" }) {
		t.Errorf("nothing says that handlers/live is left over: %+v", res.Warnings)
	}
}

// A function that handled an event of its own, and then decides who may listen.
func TestAHandleThatLiveUpdatesReplace(t *testing.T) {
	m := repoOf(t, map[string]string{"go.mod": goModText, "rdk/people.yaml": poolYAML, "rdk/may-listen.yaml": behindAnAPI("may-listen") + "input: { type: In }\noutput: { type: Out }\n"})
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Fatal(ds)
	}
	ds := again(t, m, map[string]string{"rdk/may-listen.yaml": behindAnAPI("may-listen"), "rdk/live.yaml": liveYAML})
	wantOutdated(t, ds, "handlers/may-listen/handler.go", "never calls the method Handle", "*_channel.go")
}
