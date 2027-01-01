package apply

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/scheduledtests"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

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
