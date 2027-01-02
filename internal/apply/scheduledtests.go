package apply

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/kind/scheduledtests"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// checkTestsOfNewVersions warns of a project with rollouts that go step by step, and with an API, if no tests call one: then
// only alarms judge new versions of its functions (DD-86). Without an API there is nothing that such tests could call.
func checkTestsOfNewVersions(defs []parse.Definition, graph connect.Graph, given settings.Table, envs []naming.Environment) []diag.Diagnostic {
	var api *parse.Definition
	for i, d := range defs {
		if d.Kind == (httpapi.Kind{}).Name() && (api == nil || d.Name < api.Name) {
			api = &defs[i]
		}
		if d.Kind != scheduledtests.Name {
			continue
		}
		node, _ := graph.Node(d.Name)
		if slices.ContainsFunc(node.Out, func(l connect.Link) bool { return l.TargetKind == (httpapi.Kind{}).Name() }) {
			return nil
		}
	}
	var names []string
	for _, e := range envs {
		if given.Rollout(e.Type).Strategy == policy.StrategyCanary {
			names = append(names, e.Name)
		}
	}
	if api == nil || len(names) == 0 {
		return nil
	}
	return []diag.Diagnostic{{Code: diag.CodeRolloutUntested, File: api.File,
		Summary: fmt.Sprintf("no scheduled-tests call an API of this project, so only alarms judge new code of the functions before everyone gets it in %s", settings.And(names)),
		Hint:    fmt.Sprintf("have a kind: scheduled-tests with connections: { %s: [{ calls: [an operationId] }] }. The pipeline then also runs its tests on the new versions. If alarms are enough for you, there is nothing to do", api.Name)}}
}

// checkScheduledTests warns of tests that connect to a test login, in environments where the pool has
// none. What needs the login is skipped there, and the rest passes, so nobody would notice a login that
// is broken (DD-82).
func checkScheduledTests(defs []parse.Definition, graph connect.Graph, given settings.Table, envs []naming.Environment) []diag.Diagnostic {
	var ds []diag.Diagnostic
	for _, d := range defs {
		if d.Kind != scheduledtests.Name {
			continue
		}
		node, _ := graph.Node(d.Name)
		var links []emit.Connected
		for _, l := range node.Out {
			links = append(links, emit.Connected{Target: l.Target, Kind: l.TargetKind, Settings: l.Settings})
		}
		for _, pool := range scheduledtests.LoginPools(links) {
			off := offIn(given, pool, envs)
			if len(off) == 0 {
				continue
			}
			where, types := "environment", []string{}
			if len(off) > 1 {
				where = "environments"
			}
			var names []string
			for _, e := range off {
				names, types = append(names, e.Name), append(types, e.Type+": true")
			}
			slices.Sort(types)
			allow := strings.Join(slices.Compact(types), ", ")
			ds = append(ds, diag.Diagnostic{Code: diag.CodeScheduledTestsLogin, File: d.File, Field: "connections." + pool,
				Summary: fmt.Sprintf("%q has no test logins in the %s %s, so the tests that log in are skipped there, and nothing tells you if the login breaks", pool, where, settings.And(names)),
				Hint:    fmt.Sprintf("if that is as you want it, there is nothing to do. To test the login there too, have a kind: policy/user-pool with defaults: { %s: { %s } }. Their role can then log in there, with what the scopes of the login allow", userpool.AllowField, allow)})
		}
	}
	return ds
}

// offIn is the environments in which a user pool has no test logins.
func offIn(given settings.Table, pool string, envs []naming.Environment) []naming.Environment {
	var out []naming.Environment
	for _, s := range given.All(pool) {
		if s.Name != userpool.AllowField {
			continue
		}
		for _, e := range envs {
			if s.In[e.Name].Value == false {
				out = append(out, e)
			}
		}
	}
	return out
}
