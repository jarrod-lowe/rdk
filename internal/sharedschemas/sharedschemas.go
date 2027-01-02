// Package sharedschemas reads the schemas that a definition of external-schemas takes from another repository (DD-89). rdk
// fetch writes copies of them, and a record of what they are copies of; everything else in rdk reads only those, and checks
// that they are as recorded.
package sharedschemas

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/kind/externalschemas"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/schemas"
)

// maxName is more than the name of any schema needs, so that a message stays short.
const maxName = 100

var nameRE = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?\.(yaml|json)$`)

// ValidName reports whether a schema's file in a source can have the name. The record has one of them for itself.
func ValidName(name string) bool {
	return len(name) <= maxName && nameRE.MatchString(name) && name != gitsource.RecordFile
}

// Source is the schemas of one definition.
type Source struct {
	name  string
	files []openapi.SchemaFile
}

var _ schemas.Source = Source{}

// NewSource is the source with a name whose files, by their names, are in a directory.
func NewSource(name, dir string, files map[string][]byte) Source {
	s := Source{name: name}
	for _, file := range slices.Sorted(maps.Keys(files)) {
		s.files = append(s.files, openapi.SchemaFile{Path: dir + "/" + file, Raw: files[file]})
	}
	return s
}

// Name is the definition's.
func (s Source) Name() string { return s.name }

// Files are the schemas.
func (s Source) Files() []openapi.SchemaFile { return s.files }

const instead = "To have something else here, write a schema of your own in " + schema.SchemasDir + "/. To change it for everyone, change it in the source, and take its new version"

// Read reads the copies of each definition of external-schemas, sorted by the definitions' names, and says what is wrong with
// them. What is wrong in a schema itself, schemas.Load says.
func Read(store repofs.Store, defs []parse.Definition) ([]schemas.Source, []diag.Diagnostic) {
	defs = slices.DeleteFunc(slices.Clone(defs), func(d parse.Definition) bool { return d.Kind != externalschemas.Name })
	slices.SortFunc(defs, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	var out []schemas.Source
	var ds []diag.Diagnostic
	packages := map[string]parse.Definition{}
	for _, d := range defs {
		name := schema.SchemaPackage(d.Name)
		if first, twice := packages[name]; twice {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeSchemaName, File: d.File, Field: "name",
				Summary: fmt.Sprintf("the Go package for the schemas of %q would be called %s, as that of %q (%s) is", d.Name, name, first.Name, first.File),
				Hint:    "rename one of the two, so that they differ in more than dashes"})
			continue
		}
		packages[name] = d
		files, wrong := gitsource.Read(store, d.Name, d.File, gitsource.FromAttrs(d.Attrs), ValidName, instead)
		if ds = append(ds, wrong...); len(wrong) == 0 {
			out = append(out, NewSource(d.Name, schema.FetchedPath(d.Name, ""), files))
		}
	}
	return out, ds
}

// Names is the files of a definition, by its record, and the record itself.
func Names(store repofs.Store, name string) []string {
	return gitsource.Names(store, name, ValidName)
}
