package policy

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/reasons"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// DataClassification is the kind of policy that names the project's data classifications, and says how
// strict rdk is about them (DD-78). What they come to for the definitions is decided in
// internal/classification.
const DataClassification = Prefix + "data-classification"

// The blocks of the policy. A classification has a rule only once rdk checks it, so that nobody trusts one
// that does nothing. A new rule is a field in ClassificationFields.
const (
	ClassificationsField = "classifications"
	FindingsField        = "findings"
	FindingsByKindField  = "findings_by_kind"
	ExceptionsField      = "exceptions"
)

// The rules of a classification.
const (
	CanBecomeField   = "can_become"
	MayBePublicField = "may_be_public"
)

// The fields of an exception.
const (
	ExceptionResource = "resource"
	ExceptionFinding  = "finding"
	ExceptionLevel    = "level"
	ExceptionReason   = "reason"
)

// Unclassified is what the tag says of what handles no data, or has no classification. So no
// classification can have this name.
const Unclassified = "none"

// The levels of a finding.
const (
	LevelError   = "error"
	LevelWarning = "warning"
	LevelIgnore  = "ignore"
)

// Finding is one thing that rdk can find wrong with where data goes, and whose level the project chooses.
type Finding struct {
	Name        string // as a policy has it
	Default     string // its level where no policy says
	Description string
	// Instead is what to do in place of an exception for one resource, for a finding that can have none.
	Instead string
}

// NotClassified is the finding for what handles data and has no classification.
const NotClassified = "not_classified"

// The findings about data that goes from one definition to another, or to everyone.
const (
	NotAllowed     = "not_allowed"
	Upgraded       = "upgraded"
	OpenToEveryone = "open_to_everyone"
)

// aStatement is where to accept one case of the findings about where data goes. An exception would be for the
// connections that somebody adds later, too.
const aStatement = "say which data goes there instead, with " + schema.DataClassification + " and " + schema.LoweredFrom + " on the connection or in the API's document"

// Findings are all that there are. Each has a check, and a code for which diag.HasLevel holds. One without
// a check is not here, as a policy could then set a level for nothing.
var Findings = []Finding{
	{NotClassified, LevelError, "Something that handles data has no classification, and the project has some.", ""},
	{NotAllowed, LevelError, "Data goes to a classification that it cannot become.", aStatement},
	{Upgraded, LevelWarning, "Data is kept under a higher classification.", "say which data goes there instead, with " + schema.DataClassification + " on the connection, or set the level for a kind"},
	{OpenToEveryone, LevelError, "Something that may not be public is there for everyone, with no login.", "give what is public a classification with " + MayBePublicField + ", or for a call, " + aStatement},
}

func findingNames() []string {
	var out []string
	for _, f := range Findings {
		out = append(out, f.Name)
	}
	return out
}

func levelField(name, description string) schema.Field {
	return schema.Field{Name: name, Type: schema.StringType, Choices: []string{LevelError, LevelWarning, LevelIgnore},
		Description: description, Example: LevelWarning}
}

// levelFields is a field for each finding, whose value is its level.
func levelFields() []schema.Field {
	var out []schema.Field
	for _, f := range Findings {
		out = append(out, levelField(f.Name, f.Description+" The default is "+f.Default+"."))
	}
	return out
}

// The longest name fits in a tag and in the annotation of a trace, with much to spare.
const (
	classificationPattern = `^[a-z]([a-z0-9-]{0,62}[a-z0-9])?$`
	classificationHint    = "small letters, digits and dashes, at most 64, starting with a letter and not ending with a dash"
)

// ClassificationKind is policy/data-classification.
type ClassificationKind struct{}

// NewClassification returns the kind policy/data-classification.
func NewClassification() ClassificationKind { return ClassificationKind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (ClassificationKind) Name() string { return DataClassification }

// Schema returns the field metadata.
func (ClassificationKind) Schema() schema.Kind {
	exceptionFinding := schema.Field{Name: ExceptionFinding, Type: schema.StringType, Required: true, Choices: findingNames(),
		Description: "Which finding. It is " + NotClassified + ", as an exception for any other would be for later connections too: a statement on the connection is the way.", Example: NotClassified}
	exceptionLevel := levelField(ExceptionLevel, "What it is for this resource: an error, a warning, or nothing at all.")
	exceptionLevel.Required = true
	const exception = "{ resource: scratch, finding: not_classified, level: ignore, reason: Only made-up data for trying things out }"
	return schema.Kind{
		Name: DataClassification,
		Description: "The data classifications of the project, such as internal and protected, and how strict rdk is about them. Each definition that handles data names one with " + schema.DataClassification + ", and what it makes in AWS is tagged with it. " +
			"This stops people from leaking data by accident. It is not a guarantee against a determined bad actor. Several files add up.",
		Data:     schema.HandlesNoData,
		Validate: validateClassification,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "our-data"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     "The data that this project handles"},
			{Name: ClassificationsField, Type: schema.MapType, KeyPattern: classificationPattern, KeyPatternHint: classificationHint,
				Description: "The classifications, by the names that you choose. None can be called " + Unclassified + ".",
				Example:     "{ protected: { description: Mail and addresses } }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: classificationFields(),
					Description: "One classification.", Example: "{ description: Mail and addresses }"}},
			{Name: FindingsField, Type: schema.ObjectType, Fields: levelFields(),
				Description: "How strict rdk is in the whole project: for each finding, whether it is an error, a warning, or nothing at all (ignore).",
				Example:     "{ not_classified: warning }"},
			{Name: FindingsByKindField, Type: schema.MapType, KeyPattern: `^[a-z][a-z0-9-]*$`, KeyPatternHint: "the name of a kind, such as cdn",
				Description: "The same for the definitions of one kind, by the name of the kind. It comes before what holds for the whole project.",
				Example:     "{ cdn: { not_classified: warning } }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: levelFields(),
					Description: "The levels for one kind.", Example: "{ not_classified: warning }"}},
			{Name: ExceptionsField, Type: schema.ListType,
				Description: "The same for one resource, with a reason. It comes before both of the others. One that is not needed is an error, so that none is left behind. A policy that several repositories share cannot have any.",
				Example:     "[" + exception + "]",
				Item: &schema.Field{Type: schema.ObjectType, Description: "One exception.", Example: exception,
					Fields: []schema.Field{
						{Name: ExceptionResource, Type: schema.IdentifierType, Link: schema.LinkNoData, Required: true,
							Description: "The name of the resource.", Example: "scratch"},
						exceptionFinding,
						exceptionLevel,
						{Name: ExceptionReason, Type: schema.StringType, Required: true,
							Description: fmt.Sprintf("Why it is right for this one, in %d to %d characters. The generated README shows it.", reasons.Min, reasons.Max),
							Example:     "Only made-up data for trying things out"},
					}}},
		},
	}
}

// classificationFields is what one classification says.
func classificationFields() []schema.Field {
	return []schema.Field{
		{Name: "description", Type: schema.StringType, Required: true,
			Description: "What data this is.", Example: "Mail and addresses"},
		{Name: CanBecomeField, Type: schema.ListType, Unique: true, NotEmpty: true,
			Description: "The classifications that this data may be upgraded to, such as when a function that handles protected data gets it. Upgrades follow on through others. Without it, the data stays what it is.",
			Example:     "[protected]",
			Item: &schema.Field{Type: schema.StringType, Pattern: classificationPattern, PatternHint: classificationHint,
				Description: "The name of a classification.", Example: "protected"}},
		{Name: MayBePublicField, Type: schema.BoolType,
			Description: "Whether everyone may get this data, with no login. The default is false.", Example: "true"},
	}
}

func validateClassification(attrs map[string]any) *schema.FieldError {
	classes, _ := attrs[ClassificationsField].(map[string]any)
	if _, reserved := classes[Unclassified]; reserved {
		return &schema.FieldError{Code: diag.CodeReservedName, Field: ClassificationsField + "." + Unclassified,
			Summary: fmt.Sprintf("a classification cannot be called %q: rdk tags a resource with that if it handles no data or has no classification", Unclassified),
			Hint:    "choose another name, such as public"}
	}
	levels, _ := attrs[FindingsField].(map[string]any)
	byKind, _ := attrs[FindingsByKindField].(map[string]any)
	for _, k := range slices.Sorted(maps.Keys(byKind)) {
		if set, _ := byKind[k].(map[string]any); len(set) == 0 {
			field := FindingsByKindField + "." + k
			return &schema.FieldError{Code: diag.CodeMissingField, Field: field,
				Summary: fmt.Sprintf("%q says nothing", field),
				Hint:    "add the level of a finding, for example { not_classified: warning }"}
		}
	}
	exceptions, _ := attrs[ExceptionsField].([]map[string]any)
	for i, e := range exceptions {
		for _, f := range Findings {
			if e[ExceptionFinding] == f.Name && f.Instead != "" {
				field := fmt.Sprintf("%s[%d].%s", ExceptionsField, i, ExceptionFinding)
				return &schema.FieldError{Code: diag.CodeFindingNoException, Field: field,
					Summary: fmt.Sprintf("%q is %s, which cannot have an exception, as that would be for later connections too", field, f.Name), Hint: f.Instead}
			}
		}
		field := fmt.Sprintf("%s[%d].%s", ExceptionsField, i, ExceptionReason)
		text, _ := e[ExceptionReason].(string)
		bad := func(problem, hint string) *schema.FieldError {
			return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: field, Summary: fmt.Sprintf("%q %s", field, problem), Hint: hint}
		}
		for _, p := range reasons.Check(text) {
			hint := p.Hint
			if hint == "" {
				hint = "say why this is right for this one resource: the generated README shows it to whoever reviews the project"
			}
			return bad(p.Text, hint)
		}
		if reasons.Hidden(text) {
			return bad("must be one line with no control, invisible or bidirectional character", "write it again on one line")
		}
	}
	if len(classes) == 0 && len(levels) == 0 && len(byKind) == 0 && len(exceptions) == 0 {
		return &schema.FieldError{Code: diag.CodeMissingField, Field: ClassificationsField,
			Summary: "the policy has no " + strings.Join([]string{ClassificationsField, FindingsField, FindingsByKindField}, ", no ") + " and no " + ExceptionsField + ", so it says nothing",
			Hint:    "add one, for example\n" + ClassificationExample}
	}
	return nil
}

// ClassificationExample is a block of classifications to copy, for a hint.
const ClassificationExample = "classifications:\n  internal: { description: IDs and counts that identify nobody, can_become: [protected] }\n  protected: { description: Mail and addresses }"
