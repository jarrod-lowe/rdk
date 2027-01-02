package generate

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

func TestTheReadmeSaysWhereAuditReportsGo(t *testing.T) {
	type m = map[string]any
	envs := []parse.Definition{envDef("dev", "dev"), envDef("prod", "prod")}
	policies := []parse.Definition{
		{Kind: "policy/audit", Name: "ours", File: "ours.yaml", Attrs: m{"places": m{"compliance": m{"address": m{"default": "https://audit.example.com/rdk"}}}, "wait_seconds": m{"prod": 600}}},
		{Kind: "policy/audit", Name: "where", File: "where.yaml", Attrs: m{"defaults": m{"place": m{"prod": "compliance"}}}},
	}
	for name, tt := range map[string]struct {
		defs []parse.Definition
		want string
	}{
		"no policy":  {envs, ""},
		"no default": {append(envs[:2:2], policies[0]), ""},
		"prod only": {append(envs[:2:2], policies...), "- `dev`: nothing is sent, as no policy names a place for its type\n" +
			"- `prod`: `https://audit.example.com/rdk` (place `compliance`, from `rdk/ours.yaml`, by a default in `rdk/where.yaml`). It waits up to 600 seconds (a default, from `rdk/ours.yaml`). Without a decision in that time: stop (rdk's default)\n"},
	} {
		given, ds := settings.Resolve(tt.defs)
		if len(ds) > 0 {
			t.Fatal(ds)
		}
		got := auditSection(environmentsOf(tt.defs), given)
		if !strings.HasSuffix(got, tt.want) || (got == "") != (tt.want == "") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}
