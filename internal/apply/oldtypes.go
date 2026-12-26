package apply

import (
	"fmt"
	pathpkg "path"
	"regexp"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/version"
)

// newTypesSince is the first version with the types of environment dev and prod.
const newTypesSince = "v0.3.0"

var (
	// usesType is how the user's code gets the type of the environment.
	usesType = regexp.MustCompile(`RDK_ENVIRONMENT_TYPE|rdk\.environment_type|rdk\s*\[\s*\\?"environment_type`)
	// oldType is an old name as a word of its own, and not a part of a path or a name.
	oldType = regexp.MustCompile(`(?:^|[^\w./-])(development|production)(?:$|[^\w./-])`)
)

// oldTypeWarnings names the lines to look at in what the user wrote, hooks and
// modules, on the apply that upgrades from an rdk with the old names of two types
// (DD-28). A comparison with one no longer tells production apart, and nothing else
// would say so.
//
// It is every line with an old name in code that uses the type. The word can be right
// there for another reason, and rdk cannot tell, so this refuses nothing. Nor does it
// come back at the next apply. If the version that made the last files is not known, as
// with a development build, it says nothing, as it would then say it every time.
// Comments are left alone: the hooks that rdk itself seeded have the old names in one.
func oldTypeWarnings(store repofs.Store, defs []parse.Definition, from, to string) []diag.Diagnostic {
	if from == to || !version.Older(from, newTypesSince) {
		return nil
	}
	ds := oldTypesIn(store, "hooks", func(string) bool { return true })
	for _, d := range defs {
		if u, ok := userModule(d); ok {
			ds = append(ds, oldTypesIn(store, u.ModuleDir(d.Name), func(name string) bool {
				return strings.HasSuffix(name, ".tf") || strings.HasSuffix(name, ".tf.json")
			})...)
		}
	}
	return ds
}

func oldTypesIn(store repofs.Store, dir string, wanted func(name string) bool) []diag.Diagnostic {
	var ds []diag.Diagnostic
	used := false
	var walk func(dir string)
	walk = func(dir string) {
		// What cannot be read is reported by what needs it: the check of the modules,
		// or the pipeline, which runs the hooks.
		entries, err := store.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			p := pathpkg.Join(dir, e.Name)
			if e.IsDir {
				if !strings.HasPrefix(e.Name, ".") {
					walk(p)
				}
				continue
			}
			if !wanted(e.Name) {
				continue
			}
			content, err := store.ReadFile(p)
			if err != nil {
				continue
			}
			for i, line := range strings.Split(string(content), "\n") {
				if text := strings.TrimSpace(line); strings.HasPrefix(text, "#") || strings.HasPrefix(text, "//") {
					continue
				}
				used = used || usesType.MatchString(line)
				found := oldType.FindStringSubmatch(line)
				if found == nil {
					continue
				}
				was, now := found[1], environment.OldTypes[found[1]]
				ds = append(ds, diag.Diagnostic{
					Code: diag.CodeOldEnvironmentTypeMaybe, File: p,
					Summary: fmt.Sprintf("line %d has the word %q, and the code here uses the environment's type, which is now called %q: check it", i+1, was, now),
					Hint:    fmt.Sprintf("if the word means the type, write %s, or the line no longer tells %s apart. If not, there is nothing to do. rdk says this once", now, was),
				})
			}
		}
	}
	walk(dir)
	if !used {
		return nil
	}
	return ds
}
