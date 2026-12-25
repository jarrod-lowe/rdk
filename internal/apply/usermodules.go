package apply

import (
	"errors"
	"fmt"
	"io/fs"
	pathpkg "path"
	"regexp"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/rawterraform"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// userModule returns d's kind as a UserModule, if it is one.
func userModule(d parse.Definition) (kind.UserModule, bool) {
	k, _ := kind.Lookup(d.Kind)
	u, ok := k.(kind.UserModule)
	return u, ok
}

// userModuleDirs is the directory of each definition whose module is the user's,
// by the definition's name.
func userModuleDirs(defs []parse.Definition) map[string]string {
	dirs := map[string]string{}
	for _, d := range defs {
		if u, ok := userModule(d); ok {
			dirs[d.Name] = u.ModuleDir(d.Name)
		}
	}
	return dirs
}

// checkUserModules reports each module of the user's that the generated call
// could not use: something that is not a directory in its place, or in that of
// the directory above, or a directory with no Terraform in it. A symbolic link is
// refused even when it leads to a directory: rdk does not follow one, and the
// module could then be outside the repository, where nothing reviews it. So is a
// directory whose name differs in case: on a file system that ignores case it
// would be used, and in the pipeline it would not be found.
//
// A directory that does not exist is right for a new definition: rdk makes it, and
// newModules says so. It is an error if the Terraform that the last apply
// published calls it, because it was there then: an empty module in its place
// would make the next deployment destroy what the lost one had made. That file is
// committed, so the answer is the same in every clone. If it is there and cannot be
// read, that is an error too, but only when a directory is missing: otherwise this
// apply just writes it again.
//
// It also checks that each module has the outputs its definition declares.
//
// It runs before anything is written, so that a problem in one module is reported
// with every other error.
func checkUserModules(store repofs.Store, defs []parse.Definition) (ds []diag.Diagnostic, created []diag.Diagnostic, err error) {
	if len(userModuleDirs(defs)) == 0 {
		return nil, nil, nil
	}
	unusable := func(dir, summary, hint string) diag.Diagnostic {
		return diag.Diagnostic{Code: diag.CodeModuleDirUnusable, File: dir, Summary: summary, Hint: hint}
	}
	notADirectory := func(dir string) diag.Diagnostic {
		return unusable(dir, "it is not a directory (a file, or a symbolic link, which rdk does not follow), so it cannot hold a module",
			"replace it with a real directory, or remove it and re-run")
	}
	misnamed := func(found, dir string) diag.Diagnostic {
		return unusable(found, fmt.Sprintf("its name differs from %s only in case, so it is the module on some computers and not on others, such as the pipeline's", dir),
			fmt.Sprintf("rename it to %s if it holds what the definitions name, or to something else if it does not", dir))
	}
	above, found, err := entry(store, ".", rawterraform.Dir)
	if err != nil {
		return nil, nil, err
	}
	switch above {
	case otherCase:
		return []diag.Diagnostic{misnamed(found, rawterraform.Dir)}, nil, nil
	case other:
		return []diag.Diagnostic{notADirectory(rawterraform.Dir)}, nil, nil
	}
	calledBefore := lastCalls(store)
	for _, d := range defs { // the caller sorts
		u, ok := userModule(d)
		if !ok {
			continue
		}
		dir := u.ModuleDir(d.Name)
		switch is, found, err := entry(store, rawterraform.Dir, d.Name); {
		case err != nil:
			return nil, nil, err
		case is == other:
			ds = append(ds, notADirectory(dir))
		case is == otherCase:
			ds = append(ds, misnamed(pathpkg.Join(rawterraform.Dir, found), dir))
		case is == absent:
			switch calledBefore(dir) {
			case yes:
				ds = append(ds, diag.Diagnostic{Code: diag.CodeModuleDirMissing, File: dir + "/",
					Summary: fmt.Sprintf("the module that %s names is not here. The last rdk apply used it, perhaps on another computer, and an empty one in its place would make the next deployment destroy what it created", d.File),
					Hint: fmt.Sprintf("restore it, for example with git restore %[1]s; or, if it was never committed, commit it from the computer that has it; or remove the definition, if the module should go. To start again from a skeleton, delete %[2]s and re-run",
						dir, publishedRoot)})
			case unknown:
				ds = append(ds, diag.Diagnostic{Code: diag.CodeModuleDirMissing, File: dir + "/",
					Summary: fmt.Sprintf("the module that %s names is not here, and rdk cannot tell whether it is new or lost, because it cannot read %s, which the last rdk apply wrote (is there a merge conflict in it?)", d.File, publishedRoot),
					Hint: fmt.Sprintf("resolve the conflict in %[2]s first and re-run, so that rdk can tell: keep the module calls of both sides, or, if the other side added no module, take yours with git checkout --ours %[2]s. If the module is lost, restore it as well, for example with git restore %[1]s",
						dir, publishedRoot)})
			default:
				created = append(created, newModule(u, d, dir))
			}
		case is == directory:
			files, err := store.ReadDir(dir)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, nil, cannotRead(dir, err)
			}
			if !hasTerraform(files) {
				hint := "add the module's files, or remove the directory and re-run to have the skeleton"
				if calledBefore(dir) != no {
					hint = fmt.Sprintf("restore the module's files, for example with git restore %s; or, if they were never committed, commit them from the computer that has them. To start again from a skeleton, which makes the next deployment destroy what the module created, delete both the directory and %s and re-run",
						dir, publishedRoot)
				}
				ds = append(ds, unusable(dir, "it has no .tf or .tf.json file, so there is no module to call; rdk writes a skeleton only when the directory does not exist", hint))
				continue
			}
			ds = append(ds, checkOutputs(store, u, d, dir, files)...)
		}
	}
	return ds, created, nil
}

// publishedRoot is the Terraform that the last apply published.
const publishedRoot = ManagedDir + "/" + generate.RootModule

type answer int

const (
	no answer = iota
	yes
	unknown
)

// lastCalls returns whether the last apply's Terraform calls the module in a
// directory. It is unknown if there is such a file and it cannot be read.
func lastCalls(store repofs.Store) func(dir string) answer {
	root, readErr := store.ReadFile(publishedRoot)
	return func(dir string) answer {
		if errors.Is(readErr, fs.ErrNotExist) {
			return no
		}
		calls, err := generate.CallsUserModule(root, dir)
		switch {
		case readErr != nil || err != nil:
			return unknown
		case calls:
			return yes
		}
		return no
	}
}

// newModule is the notice that rdk made a module's directory: it is the one time
// that rdk writes there, and what it wrote is not finished.
func newModule(u kind.UserModule, d parse.Definition, dir string) diag.Diagnostic {
	hint := "write the module there and commit it; rdk never changes it again"
	if outs := u.Outputs(d.Attrs); len(outs) > 0 {
		hint = fmt.Sprintf("write the module there, with its outputs (%s) in outputs.tf, and commit it: rdk never changes it again, and the next rdk apply and any deployment fail until it has them", strings.Join(outs, ", "))
	}
	return diag.Diagnostic{Code: diag.CodeModuleCreated, File: dir + "/",
		Summary: fmt.Sprintf("created a new Terraform module, which is yours, for %s", d.File), Hint: hint}
}

type occupant int

const (
	absent occupant = iota
	directory
	other
	otherCase // the name is not there, and one that differs only in case is
)

// entry says what name is in dir, judging a link as itself: a listing does not
// follow one. It also returns the name as it is there. It asks for a listing and
// not for the name, because a file system that ignores case would say yes.
func entry(store repofs.Store, dir, name string) (occupant, string, error) {
	entries, err := store.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return absent, "", nil
	}
	if err != nil {
		return absent, "", cannotRead(dir, err)
	}
	is, found := absent, ""
	for _, e := range entries {
		switch {
		case e.Name == name && e.IsDir:
			return directory, name, nil
		case e.Name == name:
			return other, name, nil
		case is == absent && strings.EqualFold(e.Name, name):
			is, found = otherCase, e.Name
		}
	}
	return is, found, nil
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
	switch is, _, err := entry(store, ".", rawterraform.Dir); {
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
