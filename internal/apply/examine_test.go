package apply

import (
	"maps"
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func memWith(files map[string]string) *repofs.Mem {
	m := repofs.NewMem()
	for name, body := range files {
		m.Files()[name] = []byte(body)
	}
	return m
}

// What reports on a project works with what an apply works with, and leaves no trace (DD-88).
func TestExamineWritesNothing(t *testing.T) {
	store := memWith(map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/assets.yaml": "kind: s3-bucket\nname: assets\ndescription: Static assets\n",
	})
	before := slices.Sorted(maps.Keys(store.Files()))
	p, err := Examine(store, "v1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if after := slices.Sorted(maps.Keys(store.Files())); !slices.Equal(before, after) {
		t.Errorf("the files are %v, and were %v", after, before)
	}
	if len(p.Definitions) != 2 || len(p.Settings.All("assets")) == 0 {
		t.Errorf("definitions %v, settings of assets %v", p.Definitions, p.Settings.All("assets"))
	}
	if len(p.Warnings) != 1 || p.Warnings[0].Code != diag.CodeNoEnvironments {
		t.Errorf("warnings = %v, want that there are no environments", p.Warnings)
	}
}

func TestExamineWarnsOfACopyThatNothingWants(t *testing.T) {
	p, err := Examine(memWith(map[string]string{
		"rdk/config.yaml":               "kind: config\nname: demo\n",
		"rdk-fetched/gone/openapi.json": "{}",
	}), "v1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(p.Warnings, func(d diag.Diagnostic) bool { return d.Code == diag.CodeFetchedUnwanted }) {
		t.Errorf("warnings = %v, want that no definition wants the copy", p.Warnings)
	}
}

func TestExamineRefusesWhatApplyRefuses(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"a field that the kind does not have": {
			"rdk/config.yaml": "kind: config\nname: demo\n",
			"rdk/assets.yaml": "kind: s3-bucket\nname: assets\ndescription: Static assets\nno_such: 1\n",
		},
		"a connection to nothing": {
			"rdk/config.yaml": "kind: config\nname: demo\n",
			"rdk/assets.yaml": "kind: s3-bucket\nname: assets\ndescription: Static assets\nconnections:\n  nothing: {}\n",
		},
		"files of a newer rdk": {
			"rdk/config.yaml":           "kind: config\nname: demo\n",
			"rdk-managed/manifest.json": `{"rdk_version":"v9.0.0","outside":[]}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, applied := Run(memWith(files), "v1.0.0")
			if applied == nil {
				t.Fatal("apply accepts it, so this tests nothing")
			}
			if _, err := Examine(memWith(files), "v1.0.0"); err == nil || err.Error() != applied.Error() {
				t.Errorf("Examine says %v, and apply %v", err, applied)
			}
		})
	}
}
