package settings

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func backups(entries, defaults m) parse.Definition {
	return parse.Definition{Kind: "policy/dynamodb-table", Name: "backups", File: "backups.yaml", Attrs: m{"backup": entries, "defaults": defaults}}
}

// A table has the entry that it names, or else the policy's default, or else rdk's own number.
func TestTheBackupsOfATable(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("live", "prod")}
	policy := backups(m{"personal-data": m{"days": m{"default": 7, "dev": "none"}}, "brief": m{"days": m{"default": 1}}}, m{"backup": m{"default": "personal-data"}})
	for name, tt := range map[string]struct {
		attrs     m
		policies  []parse.Definition
		dev, live any
		why       string // of the value in live
	}{
		"no policy says anything": {m{}, nil, 35, 35, "rdk's own default"},
		"the policy's default":    {m{}, []parse.Definition{policy}, "none", 7, `backup "personal-data" in rdk/backups.yaml`},
		"by its name":             {m{"backup_policy": "brief"}, []parse.Definition{policy}, 1, 1, `backup "brief" in rdk/backups.yaml`},
		"an entry that says none": {m{"backup_policy": "off"}, []parse.Definition{backups(m{"off": m{"days": m{"default": "none"}}}, nil)}, "none", "none", `backup "off" in rdk/backups.yaml`},
	} {
		t.Run(name, func(t *testing.T) {
			d := tableDef("main", tt.attrs)
			table, ds := Resolve(append(append([]parse.Definition{d}, tt.policies...), envs...))
			if len(ds) > 0 {
				t.Fatalf("%+v", ds)
			}
			for _, s := range table.All("main") {
				if s.Name != "backup.days" {
					continue
				}
				if diff := cmp.Diff([]any{tt.dev, tt.live}, []any{s.In["dev"].Value, s.In["live"].Value}); diff != "" {
					t.Error(diff)
				}
				if why := s.In["live"].Source.Says("rdk"); why != tt.why {
					t.Errorf("it is from %s, want %s", why, tt.why)
				}
				return
			}
			t.Error("a table has no setting backup.days")
		})
	}
}

func TestTheHintForBackupsThatNoPolicyHas(t *testing.T) {
	_, ds := Resolve([]parse.Definition{tableDef("main", m{"backup_policy": "week"})})
	if len(ds) != 1 || ds[0].Code != diag.CodePolicyEntryUnknown || ds[0].Field != "backup_policy" || !strings.Contains(ds[0].Hint, "backup:\n    week: { days: { default: 35 } }") {
		t.Errorf("%+v", ds)
	}
}
