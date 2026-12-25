package apply

import (
	"errors"
	"fmt"
	"io/fs"
	pathpkg "path"
	"regexp"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/rawterraform"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// userModuleDirs is the directory of each definition whose module is the user's,
// by the definition's name.
func userModuleDirs(defs []parse.Definition) map[string]string {
	dirs := map[string]string{}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if u, ok := k.(kind.UserModule); ok {
			dirs[d.Name] = u.ModuleDir(d.Name)
		}
	}
	return dirs
}

// checkUserModules reports each module of the user's that the generated call
// could not use: something that is not a directory in its place, or in that of
// the directory above, or a directory with no Terraform in it. A symbolic link is
// refused even when it leads to a directory: rdk does not follow one, and the
// module could then be outside the repository, where nothing reviews it. A
// directory that does not exist is right: rdk makes it.
//
// It runs before anything is written, so that a problem in one module is reported
// with every other error.
func checkUserModules(store repofs.Store, defs []parse.Definition) ([]diag.Diagnostic, error) {
	dirs := userModuleDirs(defs)
	if len(dirs) == 0 {
		return nil, nil
	}
	unusable := func(dir, summary, hint string) diag.Diagnostic {
		return diag.Diagnostic{Code: diag.CodeModuleDirUnusable, File: dir, Summary: summary, Hint: hint}
	}
	notADirectory := func(dir string) diag.Diagnostic {
		return unusable(dir, "it is not a directory (a file, or a symbolic link, which rdk does not follow), so it cannot hold a module",
			"replace it with a real directory, or remove it and re-run")
	}
	above, err := entry(store, ".", rawterraform.Dir)
	if err != nil {
		return nil, err
	}
	switch above {
	case absent:
		return nil, nil
	case other:
		return []diag.Diagnostic{notADirectory(rawterraform.Dir)}, nil
	}
	var ds []diag.Diagnostic
	for _, d := range defs { // the caller sorts
		dir, ok := dirs[d.Name]
		if !ok {
			continue
		}
		switch is, err := entry(store, rawterraform.Dir, d.Name); {
		case err != nil:
			return nil, err
		case is == other:
			ds = append(ds, notADirectory(dir))
		case is == directory:
			files, err := store.ReadDir(dir)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, cannotRead(dir, err)
			}
			if !hasTerraform(files) {
				ds = append(ds, unusable(dir, "it has no .tf or .tf.json file, so there is no module to call; rdk writes a skeleton only when the directory does not exist",
					"add the module's files, or remove the directory and re-run to have the skeleton"))
			}
		}
	}
	return ds, nil
}

type occupant int

const (
	absent occupant = iota
	directory
	other
)

// entry says what name is in dir, judging a link as itself: a listing does not
// follow one.
func entry(store repofs.Store, dir, name string) (occupant, error) {
	entries, err := store.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return absent, nil
	}
	if err != nil {
		return absent, cannotRead(dir, err)
	}
	for _, e := range entries {
		if e.Name == name {
			if e.IsDir {
				return directory, nil
			}
			return other, nil
		}
	}
	return absent, nil
}

func cannotRead(dir string, err error) error {
	return diag.Wrap(err, diag.Diagnostic{Code: diag.CodeModuleDirUnusable, File: dir,
		Summary: "cannot read it to look for the Terraform modules the definitions name",
		Hint:    "fix the problem named above, then re-run; nothing was written"})
}

// hasTerraform reports whether Terraform would read any of the files. It ignores
// names that start with a dot, as Terraform does.
func hasTerraform(files []repofs.Entry) bool {
	for _, f := range files {
		if !f.IsDir && !strings.HasPrefix(f.Name, ".") && (strings.HasSuffix(f.Name, ".tf") || strings.HasSuffix(f.Name, ".tf.json")) {
			return true
		}
	}
	return false
}

// rdkVariable finds the variable that every module written for rdk declares.
var rdkVariable = regexp.MustCompile(`(?m)^[ \t]*variable[ \t]+"?` + rawterraform.RdkInput + `"?[ \t]*\{`)

// orphanedModules warns about a module that was written for rdk and that no
// definition names any more, as orphanedHandlers does for handlers (DD-3). A
// repository may have a terraform/ of its own that has nothing to do with rdk, so
// only a directory whose Terraform declares the `rdk` variable counts.
//
// Like orphanedHandlers it runs after the tree is published and so never fails
// the apply.
func orphanedModules(store repofs.Store, defs []parse.Definition) []diag.Diagnostic {
	unreadable := func(p string, err error) diag.Diagnostic {
		return diag.Diagnostic{Code: diag.CodeModulesUnreadable, File: p,
			Summary: "cannot read it, so modules with no definition were not fully checked: " + err.Error(),
			Hint:    "fix the problem named above, then re-run; the apply itself succeeded"}
	}
	switch is, err := entry(store, ".", rawterraform.Dir); {
	case err != nil:
		return []diag.Diagnostic{unreadable(rawterraform.Dir, err)}
	case is != directory:
		return nil // checkUserModules refused it if a definition needs it
	}
	entries, err := store.ReadDir(rawterraform.Dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return []diag.Diagnostic{unreadable(rawterraform.Dir, err)}
	}
	named := userModuleDirs(defs)
	var out []diag.Diagnostic
	for _, e := range entries {
		if _, ok := named[e.Name]; ok || !e.IsDir || strings.HasPrefix(e.Name, ".") || strings.HasPrefix(e.Name, "_") {
			continue
		}
		dir := pathpkg.Join(rawterraform.Dir, e.Name)
		ours, err := writtenForRdk(store, dir)
		if err != nil {
			out = append(out, unreadable(dir, err))
			continue
		}
		if ours {
			out = append(out, diag.Diagnostic{
				Code:    diag.CodeOrphanedModule,
				File:    dir + "/",
				Summary: fmt.Sprintf("no kind: terraform definition is named %q, so nothing calls this module, and the next deployment removes what it created", e.Name),
				Hint:    "delete it if you no longer need it, or restore the definition; rdk never deletes your code",
			})
		}
	}
	return out
}

func writtenForRdk(store repofs.Store, dir string) (bool, error) {
	files, err := store.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, f := range files {
		if f.IsDir || strings.HasPrefix(f.Name, ".") || !strings.HasSuffix(f.Name, ".tf") {
			continue
		}
		b, err := store.ReadFile(pathpkg.Join(dir, f.Name))
		if err != nil {
			return false, err
		}
		if rdkVariable.Match(b) {
			return true, nil
		}
	}
	return false, nil
}
