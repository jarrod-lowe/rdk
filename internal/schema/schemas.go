package schema

import "strings"

// SchemasDir is where a project has its schemas (DD-89), each in a file of its own. The package with their types in Go has the
// same name, in the managed directory.
const SchemasDir = "schemas"

// SchemasField is the setting with which a connection names the schemas of what it carries.
const SchemasField = "schemas"

// NamesSchemas is the setting of a connection that carries data: the schemas of what goes over it. most is how many it can
// name, or 0 for any number.
func NamesSchemas(description, example string, most int) Field {
	return Field{Name: SchemasField, Type: ListType, LessSafe: NoneLessSafe, NotEmpty: true, Unique: true, MaxItems: most,
		Item:        &Field{Type: IdentifierType, Link: LinkNone, Description: "The name of a schema: that of its file in " + SchemasDir + "/, without .yaml.", Example: strings.Trim(example, "[]")},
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
		return SchemasDir + "." + GoName(t.Schema)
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
	return SchemasDir + ".New" + GoName(t.Schema)
}

// IsZero reports whether the reference names nothing.
func (t TypeRef) IsZero() bool { return t == TypeRef{} }
