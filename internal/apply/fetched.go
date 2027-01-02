package apply

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/kind/externalschemas"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/schemas"
	"github.com/jarrod-lowe/rdk/internal/settings"
	"github.com/jarrod-lowe/rdk/internal/sharedpolicies"
	"github.com/jarrod-lowe/rdk/internal/sharedschemas"
)

// readFetched reads the copies that rdk fetch keeps of files that are somewhere else, and puts
// what is in each with its definition, as readDocuments does (DD-48), and the policies of another
// repository with the definition that takes them (DD-79). An apply never gets one, and
// never writes one or deletes one. defs is not modified.
func readFetched(store repofs.Store, defs []parse.Definition) ([]parse.Definition, []diag.Diagnostic) {
	if ds := settings.CheckOnlyForRdk(defs); len(ds) > 0 {
		return defs, ds
	}
	out, ds := sharedpolicies.Read(store, defs)
	for i, d := range out {
		k, _ := kind.Lookup(d.Kind)
		f, ok := k.(kind.Fetcher)
		if !ok {
			continue
		}
		copies := map[string][]byte{}
		failed := false
		for _, want := range f.Fetches(d.Attrs) {
			file := schema.FetchedPath(d.Name, want.Name)
			raw, err := store.ReadFile(file)
			if err != nil {
				failed = true
				says := diag.Diagnostic{Code: diag.CodeFetchedMissing, File: d.File, Field: want.Field,
					Summary: fmt.Sprintf("there is no %s, the copy of %s that rdk works with", file, want.Shown()),
					Hint:    "run rdk fetch " + d.Name + ", and commit the file that it writes"}
				if !errors.Is(err, fs.ErrNotExist) {
					says.Code, says.Summary = diag.CodeFetchedUnusable, fmt.Sprintf("cannot read %s: %v", file, err)
					says.Hint = "check that it is a file, and not a directory or a link, and that you may read it"
				}
				ds = append(ds, says)
				continue
			}
			copies[want.Name] = raw
		}
		if failed {
			continue
		}
		attrs, wrong := f.WithFetched(d.Attrs, copies)
		for _, w := range wrong {
			ds = append(ds, diag.Diagnostic{Code: w.Code, File: d.File, Field: w.Field, Summary: w.Summary, Hint: w.Hint})
		}
		out[i].Attrs = attrs
	}
	return out, ds
}

// loadSchemas reads the project's own schemas, and those that it takes from other repositories. Without those that are missing
// or not as rdk fetch wrote them, nothing says what the others lack.
func loadSchemas(store repofs.Store, defs []parse.Definition) (schemas.Set, []diag.Diagnostic) {
	sources, ds := sharedschemas.Read(store, defs)
	set, more := schemas.Load(store, sources...)
	return set, append(ds, more...)
}

// withUses gives each definition whose addresses depend on what connects to it the settings of those
// connections (kind.UsedReader), and each whose own connections matter what those say, before the names
// are made. Whatever is wrong with them, the resolver
// says. defs is not modified.
func withUses(defs []parse.Definition) []parse.Definition {
	out := slices.Clone(defs)
	for i, d := range out {
		k, _ := kind.Lookup(d.Kind)
		r, ok := k.(kind.UsedReader)
		if !ok {
			continue
		}
		var uses []map[string]any
		for _, from := range defs {
			for _, c := range from.Connections {
				if c.Target == d.Name {
					uses = append(uses, c.Settings)
				}
			}
		}
		out[i].Attrs = r.WithUses(d.Attrs, uses)
	}
	return connect.WithConnections(out, kind.Lookup)
}

// Unwanted lists the copies that no definition wants, sorted. Each copy is a file in a directory of
// rdk-fetched/ with the name of a definition: anything else there is the user's. shared is the files
// that each definition of external-policies or of external-schemas has, by its name.
func Unwanted(store repofs.Store, defs []parse.Definition, shared func(name string) []string) ([]string, error) {
	wanted := map[string]bool{}
	for _, d := range defs {
		if d.Kind == externalpolicies.Name || d.Kind == externalschemas.Name {
			for _, file := range shared(d.Name) {
				wanted[schema.FetchedPath(d.Name, file)] = true
			}
		}
		k, _ := kind.Lookup(d.Kind)
		if f, ok := k.(kind.Fetcher); ok {
			for _, want := range f.Fetches(d.Attrs) {
				wanted[schema.FetchedPath(d.Name, want.Name)] = true
			}
		}
	}
	directories, err := store.ReadDir(schema.FetchedDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, dir := range directories {
		if !dir.IsDir {
			continue
		}
		files, err := store.ReadDir(path.Join(schema.FetchedDir, dir.Name))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			name := schema.FetchedPath(dir.Name, f.Name)
			if !f.IsDir && !strings.HasPrefix(f.Name, ".") && !wanted[name] {
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

func unwantedWarnings(store repofs.Store, defs []parse.Definition) []diag.Diagnostic {
	files, err := Unwanted(store, defs, func(name string) []string {
		return append(gitsource.Names(store, name, sharedpolicies.ValidName), sharedschemas.Names(store, name)...)
	})
	if err != nil {
		return []diag.Diagnostic{{Code: diag.CodeFetchedUnwanted, File: schema.FetchedDir,
			Summary: fmt.Sprintf("could not look for copies that no definition wants: %v", err),
			Hint:    "check that you may read the directory; this apply did not need it"}}
	}
	var ds []diag.Diagnostic
	for _, name := range files {
		ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedUnwanted, File: name,
			Summary: "no definition wants this copy",
			Hint:    "run rdk fetch, which deletes it, or delete it yourself"})
	}
	return ds
}

// Uses is the settings of the project's connections to each definition, by its name, for rdk
// fetch: they say what of a copy the project uses. The error is all that rdk apply would say of
// the copies and the connections.
func Uses(store repofs.Store, defs []parse.Definition) (map[string][]map[string]any, error) {
	set, schemaDiags := loadSchemas(store, defs)
	defs, wrong := readDocuments(store, defs, set, connect.Error(schemaDiags) == nil)
	defs, missing := readFetched(store, defs)
	if err := connect.Error(slices.Concat(wrong, missing, schemaDiags)); err != nil {
		return nil, err
	}
	defs, _ = giveTypes(withUses(defs))
	names, _ := NameTable(defs, naming.Default{})
	var envs []string
	for _, e := range environments(defs) {
		envs = append(envs, e.Name)
	}
	graph, ds := connect.Resolve(defs, connect.Names{Table: names, Environments: envs})
	if err := connect.Error(ds); err != nil {
		return nil, err
	}
	out := map[string][]map[string]any{}
	for _, d := range defs {
		node, _ := graph.Node(d.Name)
		for _, link := range node.Out {
			out[link.Target] = append(out[link.Target], link.Settings)
		}
	}
	return out, nil
}
