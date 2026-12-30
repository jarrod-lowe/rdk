package apply

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// checkDashboards reports each dashboard after the first, as one shows the whole project, and one in
// a project that has nothing to show (DD-62).
func checkDashboards(defs []parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	var first *parse.Definition
	shown := false
	for i, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if _, ok := k.(kind.Shown); ok {
			shown = true
		}
		if _, ok := k.(kind.Dashboard); !ok {
			continue
		}
		if first == nil {
			first = &defs[i]
			continue
		}
		ds = append(ds, diag.Diagnostic{Code: diag.CodeDashboardSecond, File: d.File, Field: "kind",
			Summary: fmt.Sprintf("%q is a second dashboard: the project has %q, in %s/%s, and one shows the whole project", d.Name, first.Name, DefsDir, first.File),
			Hint:    "remove one of the two files"})
	}
	if first != nil && !shown {
		var kinds []string
		for _, k := range kind.All() {
			if _, ok := k.(kind.Shown); ok {
				kinds = append(kinds, k.Name())
			}
		}
		ds = append(ds, diag.Diagnostic{Code: diag.CodeDashboardEmpty, File: first.File, Field: "kind",
			Summary: fmt.Sprintf("the project has nothing that the dashboard %q could show", first.Name),
			Hint:    fmt.Sprintf("remove this file until the project has a definition of one of the kinds that a dashboard shows: %s", settings.And(kinds))})
	}
	return ds
}
