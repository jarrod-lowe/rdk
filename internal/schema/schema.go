// Package schema defines the types describing a kind and its rich field
// metadata. Every authoring aid (JSON Schema, starters, skills, error text) is
// a projection of this data (DD-13); a field without documentation is a bug.
// The kinds themselves live in internal/kind and its sub-packages.
package schema

// FieldType is the YAML type a field accepts.
type FieldType string

const (
	StringType FieldType = "string"

	// IdentifierType is a string that must also be a legal Terraform identifier,
	// because it reaches generated Terraform as a label rather than as a value.
	IdentifierType FieldType = "identifier"

	// IntType is a whole number, optionally bounded by Field.Min and Max.
	IntType FieldType = "int"

	// TypeRefType names a Go type: either a known AWS event/response type
	// (one of Field.Choices) or one of the user's own. It parses to a TypeRef.
	TypeRefType FieldType = "type-ref"
)

// TypeRef is the parsed form of a TypeRefType field. Exactly one member is
// set: AWS names an entry from the field's Choices, Type names an exported Go
// identifier the user owns.
type TypeRef struct {
	AWS  string
	Type string
}

// Field describes one settable field of a kind.
type Field struct {
	Name        string
	Type        FieldType
	Required    bool
	Description string // shown in starters, docs, and error messages
	Example     string

	// Min and Max bound an IntType field, inclusive; nil means unbounded.
	Min, Max *int

	// MaxLen bounds a StringType field in characters (not bytes); 0 means
	// unbounded.
	MaxLen int

	// Choices lists the AWS names a TypeRefType field accepts under `aws:`.
	// It lives on the field, not in parse, so parse stays kind-agnostic.
	Choices []string
}

// Kind describes one definition kind.
type Kind struct {
	Name        string
	Description string
	Fields      []Field

	// Validate is an optional hook for rules that span fields or depend on the
	// parsed values (see FieldError). Parse calls it once per definition,
	// after every field has passed its own validation.
	Validate func(attrs map[string]any) *FieldError
}

// FieldError is a kind's report from Kind.Validate. Parse turns it into a
// diagnostic verbatim; Code is a diag code, held as a string so schema does
// not import diag.
type FieldError struct {
	Code    string
	Field   string
	Summary string
	Hint    string
}

// Field returns the named field, if the kind has it.
func (k Kind) Field(name string) (Field, bool) {
	for _, f := range k.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}
