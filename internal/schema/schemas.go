package schema

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// SchemasDir is where a project has its schemas (DD-89), each in a file of its own. The package with their types in Go has the
// same name, in the managed directory.
const SchemasDir = "schemas"

// SchemasField is the setting with which a connection names the schemas of what it carries.
const SchemasField = "schemas"

// A schema has the name of its file. One of another repository has that of its source before it, as in mailer/index-job.
const (
	schemaPattern   = `^[a-z]([a-z0-9-]*[a-z0-9])?(/[a-z]([a-z0-9-]*[a-z0-9])?)?$`
	schemaNameRules = "the name of a file in " + SchemasDir + "/ without .yaml, such as index-job, or for a schema of another repository the source's name first, such as mailer/index-job"
)

var schemaRE = regexp.MustCompile(schemaPattern)

// IsSchemaName reports whether a definition can name a schema so.
func IsSchemaName(name string) bool { return schemaRE.MatchString(name) }

// SplitSchema is the source of a schema, which is "" for the project's own, and its name there.
func SplitSchema(name string) (source, own string) {
	if source, own, ok := strings.Cut(name, "/"); ok {
		return source, own
	}
	return "", name
}

// BundledName is the name of a schema in a file that has those of several sources, which has no directories: that of the source is
// a part of it, as in mailer-index-job.
func BundledName(name string) string { return strings.ReplaceAll(name, "/", "-") }

// SchemaPackage is the name of the Go package with the types of a source's schemas. It ends in schemas, so that it is not the
// name of another package that the code has, such as queue or context. For the project's own schemas the source is "".
func SchemaPackage(source string) string { return strings.ReplaceAll(source, "-", "") + SchemasDir }

// SchemaGoName is what a schema adds to the name of a method, in which a source's name is a word like the others.
func SchemaGoName(name string) string { return GoName(strings.ReplaceAll(name, "/", "-")) }

// SchemaImports is what a Go file imports for the schemas among some types, each as it is in the file. managed is the path of
// rdk-managed/ in the project's module.
func SchemaImports(managed string, types ...TypeRef) []string {
	var out []string
	for _, t := range types {
		if t.Schema == "" {
			continue
		}
		source, _ := SplitSchema(t.Schema)
		line := strconv.Quote(path.Join(managed, SchemasDir, source))
		if source != "" {
			line = SchemaPackage(source) + " " + line
		}
		out = append(out, line)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// NamesSchemas is the setting of a connection that carries data: the schemas of what goes over it. most is how many it can
// name, or 0 for any number.
func NamesSchemas(description, example string, most int) Field {
	return Field{Name: SchemasField, Type: ListType, LessSafe: NoneLessSafe, NotEmpty: true, Unique: true, MaxItems: most,
		Item:        &Field{Type: StringType, LessSafe: NoneLessSafe, Pattern: schemaPattern, PatternHint: schemaNameRules, Description: "The name of a schema: that of its file in " + SchemasDir + "/, without .yaml. One of another repository has the name of its external-schemas first, as in mailer/index-job.", Example: strings.Trim(example, "[]")},
		Description: description, Example: example}
}

// SchemaUse is a place, other than the schemas of a connection, where a definition names one, or could.
type SchemaUse struct {
	// Name is the schema's. Where it names none, Type is the Go type that it names instead.
	Name, Type string
	// File and Line are for a place in a file that the definition names, and Field is the place.
	File  string
	Line  int
	Field string
	// Function is what gets or gives the data here, if the definition has a connection to that. Back says that the data is what
	// a function answers.
	Function string
	Back     bool
}

// Go is the type as code writes it: as it is in the package with its name, which is "" inside that, or that of a schema.
func (t TypeRef) Go(pkg string) string {
	switch {
	case t.Schema != "":
		source, own := SplitSchema(t.Schema)
		return SchemaPackage(source) + "." + GoName(own)
	case pkg != "":
		return pkg + "." + t.Type
	}
	return t.Type
}

// New is the function that fills in the fixed values of a schema's type, as code writes it, or "" for any other type.
func (t TypeRef) New() string {
	if t.Schema == "" {
		return ""
	}
	source, own := SplitSchema(t.Schema)
	return SchemaPackage(source) + ".New" + GoName(own)
}

// IsZero reports whether the reference names nothing.
func (t TypeRef) IsZero() bool { return t == TypeRef{} }
