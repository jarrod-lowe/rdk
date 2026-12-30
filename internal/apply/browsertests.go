package apply

import (
	pathpkg "path"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind/browsertests"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// dropBrowserSeeds takes out each test that rdk writes for a browser-tests definition whose directory
// has the same test in another file: somebody moved it there, and does not want it twice.
//
// Nothing here can say that a file of tests is out of date, as checkHandlers does for Go: what rdk
// writes beside them is the same for every definition.
func dropBrowserSeeds(store repofs.Store, set *repofs.FileSet, defs []parse.Definition) {
	for _, d := range defs {
		if d.Kind != browsertests.Name {
			continue
		}
		dir := pathpkg.Join(browsertests.Dir, d.Name)
		entries, err := store.ReadDir(dir)
		if err != nil {
			continue // it is not there, or orphans says what is wrong with it
		}
		for _, e := range entries {
			if e.IsDir || !strings.HasSuffix(e.Name, ".spec.ts") {
				continue
			}
			raw, err := store.ReadFile(pathpkg.Join(dir, e.Name))
			if err != nil {
				continue
			}
			for _, seed := range browsertests.Seeds {
				if e.Name != seed.File && strings.Contains(string(raw), `"`+seed.Test+`"`) {
					set.DropSeed(repofs.AtRepoRoot(pathpkg.Join(dir, seed.File)))
				}
			}
		}
	}
}
