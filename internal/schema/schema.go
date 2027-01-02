// Package schema defines the types describing a kind and its rich field
// metadata. Every authoring aid (JSON Schema, starters, skills, error text) is
// a projection of this data (DD-13); a field without documentation is a bug.
// The kinds themselves live in internal/kind and its sub-packages.
package schema

import (
	"fmt"
	"slices"
	"strings"
)

// FieldType is the YAML type a field accepts.
type FieldType string

const (
	StringType FieldType = "string"

	// IdentifierType is a string that must follow the resource-name rule:
	// lowercase ASCII letters, digits and dashes, starting with a letter and
	// not ending with a dash. A name reaches generated Terraform as a label and
	// also becomes bucket names, IAM names, environment variable keys and Go
	// package names, so one strict rule is applied at the front door.
	IdentifierType FieldType = "identifier"

	// IntType is a whole number, optionally bounded by Field.Min and Max.
	IntType FieldType = "int"

	// BoolType is true or false, written without quotes. The parsed value is a
	// bool.
	BoolType FieldType = "bool"

	// ScalarType is one plain value whose type is the author's choice: a string,
	// a whole number, or true or false. The parsed value is a string, an int or
	// a bool. It exists for a value that rdk passes on without knowing what it
	// means, such as an input of a module the user wrote. A fraction is refused
	// rather than rounded or reprinted: quoted, it is a string, which Terraform
	// converts.
	ScalarType FieldType = "scalar"

	// TypeRefType names a Go type: either a known AWS event/response type
	// (one of Field.Choices) or one of the user's own. It parses to a TypeRef.
	TypeRefType FieldType = "type-ref"

	// ObjectType is a mapping of named settings, described by Field.Fields.
	// It exists so related settings (a state bucket's prefix and profile) can
	// be grouped in the file without every kind inventing its own flattening.
	// The nested fields get exactly the rules top-level fields get, and are
	// named in diagnostics by their dotted path (state.prefix). The parsed
	// value is a map[string]any holding only validated, normalised values.
	// An absent object whose nested fields are all optional is present, with
	// the nested defaults applied, so a kind never has to default them itself.
	ObjectType FieldType = "object"

	// A Required ObjectType whose nested fields are all optional is a kind
	// bug: an absent object is made present with its defaults, so Required
	// could never fire. A registry test rejects it.

	// ListType is a sequence of values that all follow Field.Item's rules: strings
	// (StringType, IdentifierType), whole numbers (IntType) or objects (ObjectType,
	// described by Item.Fields). A list of lists has no use yet and so no validation to get
	// wrong. The parsed value is a []string, an []int or a []map[string]any, or an []any of numbers
	// and texts if a number can have Words. Diagnostics
	// name an item as reviewers[1].
	ListType FieldType = "list"

	// MapType is a mapping from names to values that all follow Field.Item's
	// rules: a value that is a string (StringType, IdentifierType), a whole number
	// (IntType), true or false (BoolType), any of those (ScalarType), a list (ListType,
	// described by Item.Item), or an object (ObjectType, described by Item.Fields). The keys are free, so they are not fields;
	// each must follow the resource-name rule, or the field's own KeyPattern. It exists for
	// data keyed by a name the author chooses, such as the accounts of a
	// deployment file. The parsed value is a map[string]any holding strings, ints, bools,
	// what a list parses to, or map[string]any. Diagnostics name an entry by its dotted path
	// (environments.dev.region). An absent map stays absent.
	MapType FieldType = "map"

	// FreeType is a mapping that the kind reads by itself, such as the tests of a row. Parse checks
	// only that it is a mapping, and that it has something in it. Text in it can have ${, so what
	// puts it in Terraform has to escape that. Only a setting of an offer may be one.
	FreeType FieldType = "free"

	// StatementsType is a list of IAM policy statements for the deploy role, which
	// internal/perm reads from the author's text and checks. Only a kind's own field
	// may be one, not a nested one. The parsed value is a []perm.Statement.
	StatementsType FieldType = "statements"

	// AccessType is the same for the roles of functions and modules, under the rules
	// for them. Only a kind's own field, or a setting of the objects in its own MapType field, may be one.
	AccessType FieldType = "access-statements"
)

// TypeRef is the parsed form of a TypeRefType field. Exactly one member is
// set: AWS names an entry from the field's Choices, Type names an exported Go
// identifier the user owns, and Schema names one of the project's schemas (DD-89).
type TypeRef struct {
	AWS    string
	Type   string
	Schema string
}

// DefaultType is the key of a ByType that holds for each type that is not listed.
const DefaultType = "default"

// ByType is the parsed form of an item that is given by type of environment (see
// Field.ByType): the value for each type, or for DefaultType. Which keys there may be,
// and that every environment has a value, is checked where the environments are known
// (internal/settings), and not by parse.
type ByType map[string]any

// In is the value for one type of environment, if there is one.
func (b ByType) In(typ string) (any, bool) {
	if v, ok := b[typ]; ok {
		return v, true
	}
	v, ok := b[DefaultType]
	return v, ok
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

	// Words are what an IntType field takes in place of a number, such as never. The
	// parsed value is then a string. A ListType field of strings can have them too, in place of the whole
	// list, such as anywhere for a list of Regions.
	Words []string

	// MaxLen bounds a StringType or IdentifierType field in characters (not bytes); 0 means
	// unbounded.
	MaxLen int

	// Pattern is a regular expression (Go syntax, matched against the whole
	// value, so write the anchors) a StringType field must match, with
	// PatternHint saying in words what it accepts, for the error message.
	// Both or neither: a pattern with no words is an error nobody can act on.
	Pattern     string
	PatternHint string

	// RejectNumber, on a StringType field, reports a value YAML read as a
	// number (an unquoted 123456789012) as number-not-string error
	// rather than as a plain type mismatch, because the author meant a string
	// of digits and YAML may already have dropped leading zeros.
	RejectNumber bool

	// Choices is honoured by three field types, keeping parse kind-agnostic.
	// On a TypeRefType field it lists the AWS names accepted under `aws:`. On
	// a StringType or IdentifierType field it is the closed set of values the
	// field may take (an enumeration, such as a connection profile); any other
	// value is field-not-in-choices. Other types ignore it, and a registry test
	// rejects Choices on them.
	Choices []string

	// OrSchema says that a TypeRefType field can name one of the project's schemas too.
	OrSchema bool

	// IntChoices is Choices for an IntType field, and only for one.
	IntChoices []int

	// InLimit marks a setting of an offer that may hold ${value}, a value of the caller,
	// in a function's `limits` (DD-37). Everywhere else ${ is an error. What the target makes
	// of the setting has to be only the resources and conditions of IAM statements. Only a
	// StringType setting without Choices may have it, or a ListType of such texts.
	InLimit bool

	// Placeholders are names that a StringType field may have as ${name}, which rdk fills in for each environment. All
	// else that Terraform would evaluate is still an error (DD-12). The kind has to keep Terraform from reading
	// them, as the text is otherwise written as it is.
	Placeholders []string

	// Planned marks a field that is designed and not built: giving it is a
	// not-supported-yet error, whatever its value, and no message lists it. The
	// author who read of it learns that they are early and not mistaken.
	Planned bool

	// PlannedChoices are values that Choices will have, refused in the same way.
	PlannedChoices []string

	// Default is the value used when the field is absent: nil means none. It
	// must be a value the field would itself accept (for a StringType in
	// Choices, a string). Parse applies it, so a kind receives the field
	// present; kinds that default in their own code simply leave it nil.
	Default any

	// Sized marks a setting that a size gives: `size_policy: large` in a definition, with a
	// policy to say what large means (DD-29). The kind must also have a field `size_policy`, and
	// its ModuleCall an input with the setting's name. A test over the registry checks.
	Sized bool

	// RdkDefault marks a setting that a policy's `defaults` can give (DD-30). It is rdk's
	// own value, for where neither the definition nor a policy says anything. Unlike
	// Default, parse does not apply it: a policy comes first. ModuleCall must have an
	// input with the setting's name. A test over the registry checks.
	RdkDefault any

	// RdkDefaultIn is rdk's own value for the types of environment where it is another than
	// RdkDefault (DD-49). The module is then always told, as it does not know the type.
	RdkDefaultIn map[string]any

	// OwnDefault is rdk's own value of a setting that no policy can give, for rdk explain.
	// Parse does not apply it, so that it can be told from what a definition says.
	OwnDefault any

	// Entry marks an IdentifierType field, named with PolicySuffix, whose value is the name of an entry in a policy
	// (DD-36), and describes the settings that the entry gives. The policy has a block of
	// such entries, named as EntriesBlock says, and its `defaults` can name one of them. Each
	// setting has an RdkDefault, for where no entry says anything.
	Entry []Field

	// EntriesIn is the name of that block, where it is not the one that EntryBlock says: a
	// policy has retries, and a definition asks for one of them with retry_policy.
	EntriesIn string

	// Needs is the name of another field of the kind, without which this one does nothing.
	// To give this one alone is an error, and it is then not among the settings of the
	// definition.
	Needs string

	// When marks a setting of an Entry that counts only where another setting of the same
	// entry has one value, such as read units only where the mode is provisioned. Such a
	// setting needs a value only for the types of environment where it counts. If it is
	// Required, each of those needs one, and it has no RdkDefault. To give it where it counts
	// in no environment is an error, as it would do nothing.
	When *When

	// Fields describes the settings of an ObjectType field; ignored for other
	// types, and a registry test rejects it on them.
	Fields []Field

	// Item describes each element of a ListType field, and each value of a
	// MapType field (its Type, Pattern, Choices and so on; its Name is
	// ignored; an ObjectType item's Fields describe the value's settings). Nil
	// on a list or a map is a kind bug.
	Item *Field

	// KeyPattern replaces the resource-name rule for a MapType field's keys (Go
	// syntax, matched against the whole key, so write the anchors), with
	// KeyPatternHint saying in words what it accepts. Both or neither.
	KeyPattern     string
	KeyPatternHint string

	// ByType marks a kind's own MapType field whose items may each be one value, or a
	// mapping with a value for each type of environment (DD-38), which parses to a
	// ByType. It is only for items of ScalarType, and they reach ModuleCall as text: one
	// that differs between environments as a reference to the variables files. ModuleCall
	// must have an input with the field's name. A test over the registry checks.
	//
	// It also marks a ListType field of the objects in such a map (DD-42): one list, or a
	// mapping with a list for each type. That reaches ModuleCall as a list, or a reference
	// to one.
	//
	// Inside the objects of a list of its own, a kind can also have a ListType field by type, or a MapType field whose
	// items are such lists: the roles that may have a bus's events (DD-91). No module gets those as they are. rdk
	// works out what they come to for each environment, and internal/sharedbus checks the types.
	//
	// So it is for a kind's own ListType field of texts, such as the web pages that may use a
	// bucket or an API (DD-57). An empty list is a value, unless the field is NotEmpty.
	//
	// It also marks a ScalarType setting of the objects in such a map, such as the limit of an
	// alarm: one value, or a value for each type. It reaches ModuleCall as text, or a reference.
	//
	// It also marks a kind's own StringType field, or its own ListType field of texts, which no
	// module gets: rdk or its pipeline chooses the one text or list (DD-48, DD-59).
	//
	// It is also for a StringType setting of the objects in a kind's own ListType field, whose
	// value is then one text, or a text for each type of environment. ModuleCall gets such a
	// list as a map of the objects, by their place in the list ("0", "1"), so that each value has a
	// path of its own among the settings.
	//
	// So it is for a kind's own BoolType field, such as whether a schedule runs (DD-70). It reaches ModuleCall as
	// text, "true" or "false", which Terraform takes, or a reference.
	//
	// And it is for a kind's own StringType field that only rdk has a use for, such as where a
	// document is (DD-48). ModuleCall gets that as the definition has it.
	ByType bool

	// OnlyForRdk is for a kind's own ListType field that is ByType: no module gets it, as only rdk or
	// its pipeline has a use for it, such as the addresses that an app's settings may have (DD-59).
	// A StringType field of a kind's own that is ByType is always so.
	OnlyForRdk bool

	// Unique, on a ListType field, rejects a value that appears twice.
	Unique bool

	// UniqueFold makes Unique ignore case (Alice and alice are one value),
	// for values that are case-insensitive where they are used. It has no
	// effect without Unique.
	UniqueFold bool

	// NotEmpty, on a ListType field, refuses a list with nothing in it, where that could
	// be taken for the opposite of leaving the field out.
	NotEmpty bool

	// Link says of an IdentifierType field, but for those that name an entry of a policy, whether it names another
	// definition, and whether data goes between the two (DD-78). A test over the registry finds one that says nothing.
	Link Link

	// LessSafe says which values are less safe than rdk's own default, or that none are (DD-88). A test over the
	// registry finds a field that says nothing.
	LessSafe LessSafe

	// MaxItems bounds a ListType field's length; 0 means unbounded.
	MaxItems int
}

// Link is what a field that holds a name says of data.
type Link int

// LinkNotSaid is the zero value, so that a field that forgets to say is found.
const (
	LinkNotSaid Link = iota
	LinkNone         // it names no other definition
	// LinkNoData names one, and no data goes between the two: it is for code, an address, a login or numbers.
	LinkNoData
	// LinkData names one, and data goes between the two. The kind says which (kind.DataLinker).
	LinkData
)

// Kind describes one definition kind.
type Kind struct {
	Name        string
	Description string
	Fields      []Field

	// Data is whether what a definition of the kind makes handles data (DD-78). Every kind says it. One
	// that does has DataClassificationField among its Fields. A test over the registry checks.
	Data DataHandling

	// ConnectionFields are settings that a connection to this kind can have, and that name an
	// entry of the policy about it (Field.Entry): how long to try to reach an event bus is for
	// each table or queue to choose, and the policy of the bus says what the names mean. A
	// definition of the kind itself cannot have them.
	ConnectionFields []Field

	// CallFields are the settings of the connection from a definition of this kind to the function that
	// it calls (kind.FunctionConnector). They are about the caller, so a policy about this kind can have
	// defaults for them, and entries that they name. None has the name of one of Fields. They can
	// be empty: a connection may have nothing to say but which function.
	CallFields []Field

	// KeepsData says that what a definition of the kind makes keeps the data that it gets, as a bucket does. Data
	// that is kept under a higher classification is a finding of its own.
	KeepsData bool

	// ServesEveryone says that everyone gets what a definition of the kind serves, with no login, as from a CDN.
	ServesEveryone bool

	// ForAll are settings that hold for every definition of the kind alike, and that only a policy about the kind
	// gives, at its top level: how many versions of a function are kept (DD-83). Each has an RdkDefault. A
	// definition cannot have them, and no module gets them: they are for the pipeline.
	ForAll []Field

	// Findings are what rdk can find wrong with a definition of the kind, and whose level the project chooses, under
	// findings in the policy about the kind. Each is a field with the finding's name, whose value is one of Levels, and
	// RdkDefault its level where no policy says.
	Findings []Field

	// Validate is an optional hook for rules that span fields or depend on the
	// parsed values (see FieldError). Parse calls it once per definition,
	// after every field has passed its own validation.
	Validate func(attrs map[string]any) *FieldError

	// Moved is an optional hook that sees the decoded document before any
	// field is checked, and reports each field the kind used to have that now
	// belongs somewhere else (a deployment file). It runs first so that a field
	// that moved is told where it went, not rejected as unknown or as the wrong
	// type, and it reports every moved field of the document at once, in a fixed
	// order, and parse.Dir collects them across every definition file before
	// stopping, so one run shows everything to migrate. (Any other error still
	// stops at the first file.) Each FieldError's Code must be a
	// registered code. Parse turns them into diagnostics verbatim.
	Moved func(doc map[string]any) []FieldError
}

// The levels of a finding.
const (
	LevelError   = "error"
	LevelWarning = "warning"
	LevelIgnore  = "ignore"
)

// Levels is them, from the most serious.
func Levels() []string { return []string{LevelError, LevelWarning, LevelIgnore} }

// DataHandling is whether a kind handles data: keeps it, works with it or passes it on.
type DataHandling int

// DataNotSaid is the zero value, so that a kind that forgets to say is found.
const (
	DataNotSaid DataHandling = iota
	HandlesData
	HandlesNoData // it has only code, settings, addresses or numbers about how things run
)

// DataClassification is the name of the field with which a definition says what data it is prepared to
// handle. It names an entry of a policy, and is the one such field that does not end in PolicySuffix.
const DataClassification = "data_classification"

// DataClassificationField is that field, for each kind that handles data. That there is one, and
// that it names one of the project's, is for internal/classification, which sees every definition.
func DataClassificationField() Field {
	return Field{Name: DataClassification, Type: IdentifierType,
		Description: "Which of the project's data classifications this is prepared to handle. The names are the project's own, in a policy/data-classification. " +
			"In a project that has some, each definition of this kind needs one, and what it makes in AWS has it as the tag rdk:classification.",
		Example: "protected"}
}

// EncryptionKey is the name of the field with which a store names the project's own encryption key that it uses (DD-84).
const EncryptionKey = "encryption_key"

// EncryptionKeyField is that field, for each kind that can have a key. what is what the key encrypts, and switching is
// what happens to what is there when the field is added or changed.
func EncryptionKeyField(what, switching string) Field {
	return Field{Name: EncryptionKey, Type: IdentifierType, Link: LinkNoData,
		Description: "The encryption-key that encrypts " + what + ". Without it, the key is one of AWS's. What connects gets the use of the key too. " + switching,
		Example:     "mail-key"}
}

// LogKeyField is that field of $logs, for the log of a definition (DD-90).
func LogKeyField() Field {
	return Field{Name: EncryptionKey, Type: IdentifierType, Link: LinkNoData,
		Description: "The encryption-key that encrypts the log. Without it, the key is one of AWS's. New lines use the key, and those that are there keep the one that they have. Whoever reads the log needs the use of each.",
		Example:     "notes-key"}
}

// OldEncryptionKeys is the name of the field with which a store names the keys that it used before, and that some of what it
// holds may still need.
const OldEncryptionKeys = "old_encryption_keys"

// OldEncryptionKeysField is that field, for each kind with EncryptionKeyField whose data keeps the key that it was written
// with. until is when an entry can go.
func OldEncryptionKeysField(until string) Field {
	return Field{Name: OldEncryptionKeys, Type: ListType, Unique: true, NotEmpty: true,
		Description: "The keys that were the " + EncryptionKey + " before, and that some of what is there may still need. What connects can then still read with them, and never writes with one. " +
			"When you change or remove " + EncryptionKey + ", put the old key here in the same change. " + until,
		Example: "[old-mail-key]",
		Item: &Field{Type: IdentifierType, Link: LinkNoData,
			Description: "The name of an encryption-key.", Example: "old-mail-key"}}
}

// The other two fields with which a connection states which data it carries, beside DataClassification.
const (
	ClassificationReason = "classification_reason"
	LoweredFrom          = "classification_lowered_from"
)

// DataStatement says which data goes along a connection, in a call of an API, or out of a function, where that
// is not the sender's (DD-78). Whoever reads it has checked its form, and internal/classification checks the rest.
type DataStatement struct {
	Class  string
	Reason string // empty if there is none
	// LoweredFrom is the classifications that it is lowered from, as the author wrote them.
	LoweredFrom []string
	Place
}

// Place is where something is in a file: a line, or 0 if it is not known, and a field.
type Place struct {
	Line  int
	Field string
}

// ClassificationLowered is what the audit report calls data that is said to be less than what it comes from (DD-88).
const ClassificationLowered = "classification-lowered"

// DataStatementFields are the fields of a statement on a connection. The last one can be one name, too.
func DataStatementFields() []Field {
	return []Field{
		{Name: DataClassification, Type: IdentifierType, Required: true, Link: LinkNone,
			Description: "Which data this connection carries, if that is not what the sender is prepared to handle.", Example: "internal"},
		{Name: ClassificationReason, Type: StringType, LessSafe: NoneLessSafe,
			Description: "Why that is so. The generated README shows it.", Example: "Only the IDs of threads that changed"},
		{Name: LoweredFrom, Type: ListType, LessSafe: LessSafeIfGiven(ClassificationLowered), Unique: true, NotEmpty: true,
			Description: "The sender's classification, if its data could not become this one.", Example: "protected",
			Item: &Field{Type: IdentifierType, Link: LinkNone, Description: "The name of a classification.", Example: "protected"}},
	}
}

// FieldError is a kind's report from Kind.Validate. Parse turns it into a
// diagnostic verbatim; Code is a diag code, held as a string so schema does
// not import diag.
type FieldError struct {
	Code    string
	Field   string
	Summary string
	Hint    string

	// File and At are where it is, if that is in a file which the definition names, and not in the definition.
	File string
	At   int
	// Connection is the target of the connection that is not there. The report is left out if there is one, which
	// then has something else wrong with it.
	Connection string
}

// When is the setting, and the value of it, for which another setting counts.
type When struct {
	Setting, Is string
	// Not is in place of Is, for a setting that counts wherever the other one has any value but this.
	Not string
}

// Counts reports whether the setting counts beside this value of the other one.
func (w When) Counts(v any) bool {
	if w.Not != "" {
		return v != w.Not
	}
	return v == w.Is
}

// String is when the setting counts, in words.
func (w When) String() string {
	if w.Not != "" {
		return w.Setting + " is not " + w.Not
	}
	return w.Setting + " is " + w.Is
}

// Fact is one thing that the README says of a definition: see kind.Catalogued.
type Fact struct {
	Name, Value string
	Code        bool // the value is written as code
}

// Settings is what the settings of one definition come to in one environment, once
// policies have had their say, for the rules that a kind has for them together.
type Settings struct {
	Where string // "in prod", for a message
	// Environment is the environment's name. It is empty while the project has none.
	Environment string
	// Type is the type of the environment. It is empty while the project has none, when these are
	// the settings for each type that there could be.
	Type string
	// Values is by SettingName. One that has no value here is absent.
	Values map[string]any
	// Origins is where a policy says each value, by SettingName. One that a policy does not
	// give is absent.
	Origins map[string]Origin
}

// Origin is the file of a policy, and the name of the entry in it with a value. The name is
// empty for a default.
type Origin struct{ File, Entry string }

// Get is the value of the setting with a path.
func (s Settings) Get(path ...string) (any, bool) {
	v, ok := s.Values[SettingName(path...)]
	return v, ok
}

// PolicySuffix ends the name of each field whose value is a name that a policy defines, so
// that a definition shows which of its fields those are. The policy, and all that
// is said of the values, have the name without it.
const PolicySuffix = "_policy"

// PolicyField is the field with which a definition asks for what a policy has under block.
func PolicyField(block string) string { return block + PolicySuffix }

// EntryUse is an entry of a policy that a definition can ask for in one of its connections. The policy is
// about what it connects to: how long to try to reach a bus, for each event that a table sends there.
// Or it is about the definition's own kind, if the connection is to the function that it calls: how
// often a queue tries again.
type EntryUse struct {
	About string // that kind
	Field Field  // the field that names the entry, one of the kind's ConnectionFields, or of its CallFields
	Name  string // the entry, or empty if the definition names none
	At    string // where the definition names it, such as connections.events[0].retry_policy
	// To is where the module's input has the settings of the entry.
	To []string
}

// EntryBlock is what a policy calls one of what f asks for: retention for the field
// retention_policy. A default for it, and the settings that it comes to, have that name.
func (f Field) EntryBlock() string { return strings.TrimSuffix(f.Name, PolicySuffix) }

// EntriesBlock is the name of the block of a policy that has the entries that f names.
func (f Field) EntriesBlock() string {
	if f.EntriesIn != "" {
		return f.EntriesIn
	}
	return f.EntryBlock()
}

// PolicyFields are the fields that a policy about the kind can speak of: its own, those of its connection
// to a function, and those of the connections to it.
func (k Kind) PolicyFields() []Field {
	return slices.Concat(k.CallFields, k.Fields, k.ConnectionFields)
}

// EntryFields are those that name an entry of the policy.
func (k Kind) EntryFields() []Field {
	return slices.DeleteFunc(k.PolicyFields(), func(f Field) bool { return len(f.Entry) == 0 })
}

// ValueText is a parsed value in words, as an author would write it: a list is
// [60, 300].
func ValueText(v any) string {
	if list, ok := v.([]int); ok {
		return strings.ReplaceAll(fmt.Sprint(list), " ", ", ")
	}
	return fmt.Sprint(v)
}

// SettingName is the name of a setting that is inside others, such as
// folders.mail.remove_after_days.
func SettingName(path ...string) string { return strings.Join(path, ".") }

// Field returns the named field, if the kind has it.
func (k Kind) Field(name string) (Field, bool) {
	for _, f := range k.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}
