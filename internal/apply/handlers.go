package apply

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	pathpkg "path"
	"slices"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/kind/deploytests"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/liveupdates"
	"github.com/jarrod-lowe/rdk/internal/kind/scheduledtests"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// checkHandlers compares the user's Go files for each function, and for each definition of
// tests, with what this apply generates. rdk never changes or deletes them
// (DD-3), so it says what no longer fits: the compiler does too, but not why, or what to do.
// Only the names in the files count, and a file that cannot be read as Go is left to the
// compiler.
//
// It also takes a seed out of set if the user has put what is in it into another file: the
// seed would declare it again.
func checkHandlers(store repofs.Store, set *repofs.FileSet, defs []parse.Definition, module string) []diag.Diagnostic {
	callers := generate.Callers(defs)
	var generated map[string]goPackage
	var out []diag.Diagnostic
	for _, d := range defs {
		top, tests := HandlersDir, false
		switch d.Kind {
		case "lambda":
		case liveupdates.Name, stepfunction.Name: // only the types of its messages or answers, which rdk names nowhere but in the seeds
			if files, _ := goFiles(store, pathpkg.Join(top, d.Name), false); len(files) > 0 {
				dropSeeds(set, pathpkg.Join(top, d.Name), files)
			}
			continue
		case deploytests.Name:
			top, tests = deploytests.Dir, true
		case scheduledtests.Name:
			top, tests = scheduledtests.Dir, true
		default:
			continue
		}
		dir := pathpkg.Join(top, d.Name)
		files, warning := goFiles(store, dir, tests)
		if warning != nil {
			out = append(out, *warning)
		}
		if len(files) == 0 {
			continue
		}
		dropSeeds(set, dir, files)
		if generated == nil {
			generated = generatedPackages(set)
		}
		var caller *generate.Caller
		if c := callers[d.Name]; len(c) > 0 {
			caller = &c[0]
		}
		for _, name := range slices.Sorted(maps.Keys(files)) {
			var old *diag.Diagnostic
			if tests {
				old = outdatedTests(dir, name, files[name], generated, module)
				if old != nil && d.Kind == scheduledtests.Name {
					old.Code = diag.CodeScheduledTestOutdated
				}
			} else {
				old = outdated(dir, name, files[name], generated, module, caller)
			}
			if old != nil {
				out = append(out, *old)
			}
		}
	}
	return out
}

// goFiles reads the Go files of one directory by name, without tests unless those are asked for.
func goFiles(store repofs.Store, dir string, tests bool) (map[string]*ast.File, *diag.Diagnostic) {
	entries, err := store.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, &diag.Diagnostic{Code: diag.CodeHandlersUnreadable, File: dir + "/",
			Summary: "cannot list it, so whether the code still fits was not checked: " + err.Error(),
			Hint:    "fix the problem named above, then re-run"}
	}
	files := map[string]*ast.File{}
	for _, e := range entries {
		if e.IsDir || !strings.HasSuffix(e.Name, ".go") || !tests && strings.HasSuffix(e.Name, "_test.go") || strings.HasPrefix(e.Name, ".") || strings.HasPrefix(e.Name, "_") {
			continue
		}
		if raw, err := store.ReadFile(pathpkg.Join(dir, e.Name)); err == nil {
			if f, err := parser.ParseFile(token.NewFileSet(), e.Name, raw, 0); err == nil {
				files[e.Name] = f
			}
		}
	}
	return files, nil
}

// dropSeeds takes out the seeds for dir that declare what one of the files there has, under
// another file name.
func dropSeeds(set *repofs.FileSet, dir string, files map[string]*ast.File) {
	have := map[string]bool{}
	for _, f := range files {
		for _, name := range declared(f) {
			have[name] = true
		}
	}
	for seed, raw := range set.Seeds() {
		if pathpkg.Dir(seed) != dir || files[pathpkg.Base(seed)] != nil {
			continue // Materialize leaves a file that is there alone
		}
		f, err := parser.ParseFile(token.NewFileSet(), seed, raw, 0)
		if err == nil && slices.ContainsFunc(declared(f), func(name string) bool { return have[name] }) {
			set.DropSeed(repofs.AtRepoRoot(seed))
		}
	}
}

// declared lists the types, functions, constants and variables of a file, and its methods as
// Type.Method.
func declared(f *ast.File) []string {
	var out []string
	add := func(name string) {
		if name != "_" && name != "init" {
			out = append(out, name)
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if r := receiver(d); r != "" {
				add(r + "." + d.Name.Name)
			} else if d.Recv == nil {
				add(d.Name.Name)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					add(s.Name.Name)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						add(n.Name)
					}
				}
			}
		}
	}
	return out
}

func receiver(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) != 1 {
		return ""
	}
	t := d.Recv.List[0].Type
	if p, ok := t.(*ast.StarExpr); ok {
		t = p.X
	}
	name, _ := t.(*ast.Ident)
	if name == nil {
		return ""
	}
	return name.Name
}

// goPackage is a package that this apply generates.
type goPackage struct {
	name     string
	declared map[string]bool
	calls    map[string]bool // the methods of its interface Calls; nil if it has none
}

// generatedPackages reads the packages in the managed directory, by their paths in it.
func generatedPackages(set *repofs.FileSet) map[string]goPackage {
	out := map[string]goPackage{}
	for name, raw := range set.ManagedFiles() {
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, raw, 0)
		if err != nil {
			continue
		}
		p, ok := out[pathpkg.Dir(name)]
		if !ok {
			p = goPackage{name: f.Name.Name, declared: map[string]bool{}}
		}
		for _, d := range declared(f) {
			p.declared[d] = true
		}
		if calls := interfaceCalls(f); calls != nil {
			p.calls = calls
		}
		out[pathpkg.Dir(name)] = p
	}
	return out
}

func interfaceCalls(f *ast.File) map[string]bool {
	var out map[string]bool
	ast.Inspect(f, func(n ast.Node) bool {
		if s, ok := n.(*ast.TypeSpec); ok && s.Name.Name == "Calls" {
			if i, ok := s.Type.(*ast.InterfaceType); ok {
				out = map[string]bool{}
				for _, m := range i.Methods.List {
					for _, name := range m.Names {
						out[name.Name] = true
					}
				}
			}
		}
		return out == nil
	})
	return out
}

// unfit finds what a file of the user's uses of rdk's that is not generated any more: a package,
// by its path in the managed directory, or names in the packages that are, sorted.
func unfit(f *ast.File, generated map[string]goPackage, module string) (gone string, missing []string) {
	imported := map[string]string{} // by the name in this file
	for _, i := range f.Imports {
		full, _ := strconv.Unquote(i.Path.Value)
		pkg, ours := strings.CutPrefix(full, module+"/"+ManagedDir+"/")
		if !ours {
			continue
		}
		p, ok := generated[pkg]
		if !ok {
			return pkg, nil
		}
		local := p.name
		if i.Name != nil {
			local = i.Name.Name
		}
		imported[local] = pkg
	}
	names := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok {
			// Obj is nil for the name of a package, and set for a variable of the same name.
			if x, ok := s.X.(*ast.Ident); ok && x.Obj == nil && imported[x.Name] != "" && !generated[imported[x.Name]].declared[s.Sel.Name] {
				names[x.Name+"."+s.Sel.Name] = true
			}
		}
		return true
	})
	return "", slices.Sorted(maps.Keys(names))
}

// outdatedTests is outdated for a file of tests.
func outdatedTests(dir, name string, f *ast.File, generated map[string]goPackage, module string) *diag.Diagnostic {
	gone, missing := unfit(f, generated, module)
	if gone != "" {
		missing = []string{ManagedDir + "/" + gone}
	}
	if len(missing) == 0 {
		return nil
	}
	return &diag.Diagnostic{Code: diag.CodeDeployTestOutdated, File: pathpkg.Join(dir, name),
		Summary: "it uses " + strings.Join(missing, ", ") + ", which rdk does not generate any more: the definition does not name the call, the API or the site now, or the call has another operationId",
		Hint:    "delete the file, or move its tests to the file of the call's new name. rdk does not change or delete it, as it is yours. The tests do not compile until then"}
}

// outdated says what in one file of the user's no longer fits what rdk generates, or returns
// nil.
func outdated(dir, name string, f *ast.File, generated map[string]goPackage, module string, caller *generate.Caller) *diag.Diagnostic {
	warn := func(summary, hint string) *diag.Diagnostic {
		return &diag.Diagnostic{Code: diag.CodeHandlerOutdated, File: pathpkg.Join(dir, name), Summary: summary, Hint: hint}
	}
	const yours = " rdk does not change or delete it, as it is yours."
	const noQueue = "no queue names this function now, so its Handler needs the method Handle, with the input and output of the definition: move the code there, and delete this file." +
		yours + " The function does not compile until then"
	const noSchedule = "no schedule starts this function now, so its Handler needs the method Handle, with the input and output of the definition: move the code there, and delete this file." +
		yours + " The function does not compile until then"
	const noStep = "no step calls this function now, so its Handler needs the method Handle, with the input and output of the definition: move the code there, and delete this file." +
		yours + " The function does not compile until then. A job that still has such a step fails there"
	gone, missing := unfit(f, generated, module)
	if gone != "" {
		hint := "remove what uses it." + yours + " The function does not compile until then"
		if caller == nil && (strings.HasPrefix(gone, "api/") || gone == "httpapi") {
			hint = "no http-api calls this function now, so its Handler needs the method Handle, with the input and output of the definition: move the code there, and delete this file." +
				yours + " The function does not compile until then"
		}
		if caller == nil && gone == "queue" {
			hint = noQueue
		}
		if caller == nil && gone == "schedule" {
			hint = noSchedule
		}
		if caller == nil && gone == "step" {
			hint = noStep
		}
		if caller == nil && strings.HasPrefix(gone, "channels/") {
			hint = "no live-updates names this function now, so its Handler needs the method Handle, with the input and output of the definition: move what you need there, and delete this file." +
				yours + " The function does not compile until then"
		}
		return warn("it imports "+ManagedDir+"/"+gone+", which rdk does not generate any more", hint)
	}
	if len(missing) > 0 && caller != nil && caller.Kind == liveupdates.Name {
		return warn("it uses "+strings.Join(missing, ", ")+", which the generated code does not have: the live updates "+caller.Name+" have no such channel now, or its values have other names",
			"if a channel has a new name, move the code to the method in its new file here, *_channel.go, and delete this one; if it is gone, delete its method."+yours+" The function does not compile until then")
	}
	if len(missing) > 0 {
		return warn("it uses "+strings.Join(missing, ", ")+", which the generated code does not have: what that came from has another name now, or is gone",
			"if a call has a new operationId, move the code to the call's new file here, and delete this one; if a call is gone, delete its method; if a schema changed, use the new type."+yours+" The function does not compile until then")
	}
	if caller == nil {
		// Another function's queue or schedule still has rdk generate what this file imports.
		for _, d := range f.Decls {
			m, ok := d.(*ast.FuncDecl)
			if !ok || receiver(m) != "Handler" {
				continue
			}
			if takesMessage(m) {
				return warn("rdk never calls the method "+m.Name.Name+": it takes a queue's message", noQueue)
			}
			if takesRun(m) {
				return warn("rdk never calls the method "+m.Name.Name+": it takes a schedule's run", noSchedule)
			}
			if doesStep(name, m) {
				return warn("rdk never calls the method "+m.Name.Name+": it does a step", noStep)
			}
		}
		return nil
	}
	calls := generated[caller.Package].calls
	if caller.Step != "" {
		for _, d := range f.Decls {
			if m, ok := d.(*ast.FuncDecl); ok && receiver(m) == "Handler" && !calls[m.Name.Name] && m.Name.IsExported() && (m.Name.Name == "Handle" || doesStep(name, m) || takesMessage(m) || takesRun(m)) {
				return warn(fmt.Sprintf("no step now has the method %s: this function has a method for each step that calls it, and none is called that", m.Name.Name),
					"if a step has a new name, copy the code to the method in its new file here, *_step.go. Jobs that started before still call this method, so keep it until they are over, and then delete it."+yours+" Until a method is written, its step fails")
			}
		}
		return nil
	}
	if caller.Shared { // by definitions of the same kind, each with a method
		failing := " Until a method is written, each message for it fails, and is set aside after its last try"
		if caller.Input == lambda.ScheduleStart {
			failing = " Until a method is written, each run of its schedule fails, and is lost after its third try"
		}
		for _, d := range f.Decls {
			if m, ok := d.(*ast.FuncDecl); ok && receiver(m) == "Handler" && !calls[m.Name.Name] && m.Name.IsExported() && (m.Name.Name == "Handle" || takes(m, caller.Input) || takesMessage(m) || takesRun(m)) {
				return warn(fmt.Sprintf("rdk never calls the method %s: this function has a method for each %s that names it, and none is called that", m.Name.Name, caller.Kind),
					"if a "+caller.Kind+" has a new name, move the code to the method in its new file here, *_"+caller.Kind+".go, and delete this one; if it is gone, delete the method."+yours+failing)
			}
		}
		return nil
	}
	for _, d := range f.Decls {
		m, ok := d.(*ast.FuncDecl)
		if !ok || receiver(m) != "Handler" || calls[m.Name.Name] || !m.Name.IsExported() || m.Name.Name != "Handle" && !takes(m, caller.Input) {
			continue
		}
		if caller.Kind == liveupdates.Name {
			return warn(fmt.Sprintf("rdk never calls the method %s: the live updates %q have a method for each channel, and none of this name", m.Name.Name, caller.Name),
				"move what you need of it to the methods in the files *_channel.go here, and delete it."+yours+" Until a channel's method is written, nobody may listen")
		}
		return warn(fmt.Sprintf("rdk never calls the method %s: the %s %q has a method for each of its calls, and none of this name", m.Name.Name, caller.Kind, caller.Name),
			"move what you need of it to the methods in the files *_call.go here, and delete it."+yours+" Until a call's method is written, the caller gets a 501")
	}
	return nil
}

// takesMessage reports whether a method has a parameter of the type queue.Message[...].
func takesMessage(m *ast.FuncDecl) bool {
	return slices.ContainsFunc(m.Type.Params.List, func(p *ast.Field) bool {
		i, ok := p.Type.(*ast.IndexExpr)
		if !ok {
			return false
		}
		s, ok := i.X.(*ast.SelectorExpr)
		return ok && s.Sel.Name == "Message"
	})
}

// takesRun reports whether a method has a parameter of the type schedule.Run.
func takesRun(m *ast.FuncDecl) bool {
	return slices.ContainsFunc(m.Type.Params.List, func(p *ast.Field) bool {
		s, ok := p.Type.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		pkg, ok := s.X.(*ast.Ident)
		return ok && pkg.Name == "schedule" && s.Sel.Name == "Run"
	})
}

// doesStep reports whether a method in a file with this name is for a step of a step function: rdk made the file, or
// the method takes a step.Token.
func doesStep(file string, m *ast.FuncDecl) bool {
	return m.Name.IsExported() && strings.HasSuffix(file, "_step.go") || slices.ContainsFunc(m.Type.Params.List, func(p *ast.Field) bool {
		s, ok := p.Type.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		pkg, ok := s.X.(*ast.Ident)
		return ok && pkg.Name == "step" && s.Sel.Name == "Token"
	})
}

// takes reports whether a method has a parameter of the type of AWS's with this name.
func takes(m *ast.FuncDecl, typ string) bool {
	return slices.ContainsFunc(m.Type.Params.List, func(p *ast.Field) bool {
		s, ok := p.Type.(*ast.SelectorExpr)
		return ok && s.Sel.Name == typ
	})
}
