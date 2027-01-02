package policy

import (
	"cmp"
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
	RegionsField     = "regions"
	CanBecomeField   = "can_become"
	MayBePublicField = "may_be_public"
	EncryptionField  = "encryption"
	MinimumTLSField  = "minimum_tls"
	MaximumLogsField = "maximum_log_retention_days"
	// MaximumTracesField is compared with how long AWS keeps every trace, which nobody can change.
	MaximumTracesField = "maximum_trace_retention_days"
)

// Anywhere is in the place of a list of Regions.
const Anywhere = "anywhere"

// The least encryption at rest, from the weakest. Every store that rdk makes has the first. The second is a key of the
// project's own (DD-84).
const (
	EncryptionAWSKey = "aws-key"
	EncryptionOwnKey = "own-key"
)

// EncryptionStrength ranks them. None at all is the lowest.
func EncryptionStrength(least string) int {
	return slices.Index([]string{EncryptionAWSKey, EncryptionOwnKey}, least)
}

// The fields of an exception.
const (
	ExceptionResource = "resource"
	ExceptionFinding  = "finding"
	ExceptionLevel    = "level"
	ExceptionReason   = "reason"
	ExceptionRegions  = "accepted_regions"
)

// Unclassified is what the tag says of what handles no data, or has no classification. No classification
// can have this name, as names have no colons.
const Unclassified = "rdk:none"

// AnyClassification is what the tag of an encryption key says if it may be used for data of any classification (DD-84). No
// classification can have this name, as names have no colon.
const AnyClassification = "rdk:any"

// What the audit report calls a level that makes less of a finding than rdk does by itself (DD-88): one for the
// project or a kind, and one for a resource.
const (
	FindingLowered   = "finding-lowered"
	FindingException = "finding-exception"
)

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

// The findings about where a definition's data is, with which TLS someone gets at it, its logs and traces, and its encryption.
const (
	OutsideRegions    = "outside_regions"
	TLSTooOld         = "tls_too_old"
	LogsKeptTooLong   = "logs_kept_too_long"
	TracesKeptTooLong = "traces_kept_too_long"
	// EncryptionTooWeak is about what a definition stores, and about its log and its traces (DD-90).
	EncryptionTooWeak = "encryption_too_weak"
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
	{OutsideRegions, LevelError, "Data is stored, processed or sent outside the Regions of its classification.", ""},
	{TLSTooOld, LevelError, "Something accepts an older version of TLS than the least of its classification.", ""},
	{LogsKeptTooLong, LevelError, "A log is kept for longer than its classification allows.", ""},
	{TracesKeptTooLong, LevelError, "Traces are recorded, and AWS keeps them for longer than their classification allows.", ""},
	{EncryptionTooWeak, LevelError, "Data is kept with weaker encryption than the least of its classification.", ""},
}

// exceptionNames is the findings that can have an exception for one resource.
func exceptionNames() []string {
	var out []string
	for _, f := range Findings {
		if f.Instead == "" {
			out = append(out, f.Name)
		}
	}
	return out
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
		level := levelField(f.Name, f.Description+" The default is "+f.Default+".")
		lower := []any{LevelIgnore}
		if f.Default == LevelError {
			lower = append(lower, LevelWarning)
		}
		level.LessSafe = schema.LessSafeIf(FindingLowered, lower...)
		out = append(out, level)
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
		Description: "Which finding: " + strings.Join(exceptionNames(), ", ") + ". An exception for any other would be for later connections too: a statement on the connection is the way.", Example: NotClassified}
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
				Description: "The classifications, by the names that you choose.",
				Example:     "{ protected: { description: Mail and addresses, regions: [ap-southeast-2] } }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: classificationFields(),
					Description: "One classification.", Example: "{ description: Mail and addresses, regions: [ap-southeast-2] }"}},
			{Name: FindingsField, Type: schema.ObjectType, Fields: levelFields(),
				Description: "How strict rdk is in the whole project: for each finding, whether it is an error, a warning, or nothing at all (ignore).",
				Example:     "{ not_classified: warning }"},
			{Name: FindingsByKindField, Type: schema.MapType, KeyPattern: `^[a-z][a-z0-9-]*$`, KeyPatternHint: "the name of a kind, such as cdn",
				Description: "The same for the definitions of one kind, by the name of the kind. It comes before what holds for the whole project.",
				Example:     "{ cdn: { not_classified: warning } }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: levelFields(),
					Description: "The levels for one kind.", Example: "{ not_classified: warning }"}},
			// Only one that makes less of the finding than rdk does by itself (classification.Level.Loosened).
			{Name: ExceptionsField, Type: schema.ListType, LessSafe: schema.LessSafeIfGiven(FindingException),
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
						regionsField(ExceptionRegions, "Which Regions this is for, with "+OutsideRegions+", which needs it. Any other Region is still a finding. "+Anywhere+" is only for what is in no list of Regions, such as a CDN. "+
							"For a function, it is also where its role may call AWS. Leave it out if the level is error, which is for every Region.", "[us-west-2]"),
					}}},
		},
	}
}

func regionsField(name, description, example string) schema.Field {
	return schema.Field{Name: name, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Words: []string{Anywhere}, Unique: true, NotEmpty: true, Description: description, Example: example,
		Item: &schema.Field{Type: schema.StringType, Pattern: regionPattern, PatternHint: "the code of an AWS Region, such as ap-southeast-2",
			Description: "An AWS Region.", Example: "ap-southeast-2"}}
}

// regionPattern is as in a deployment file (internal/deployment), which a test compares.
const regionPattern = `^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`

func intp(n int) *int { return &n }

// classificationFields is what one classification says.
func classificationFields() []schema.Field {
	return []schema.Field{
		{Name: "description", Type: schema.StringType, Required: true,
			Description: "What data this is.", Example: "Mail and addresses"},
		withRequired(regionsField(RegionsField, "The AWS Regions where this data may be stored, processed and sent, or "+Anywhere+". A function that handles it may call AWS in no others.", "[ap-southeast-2]")),
		{Name: CanBecomeField, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Unique: true, NotEmpty: true,
			Description: "The classifications that this data may be upgraded to, such as when a function that handles protected data gets it. Upgrades follow on through others. Without it, the data stays what it is.",
			Example:     "[protected]",
			Item: &schema.Field{Type: schema.StringType, Pattern: classificationPattern, PatternHint: classificationHint,
				Description: "The name of a classification.", Example: "protected"}},
		{Name: MayBePublicField, Type: schema.BoolType, LessSafe: schema.NoneLessSafe,
			Description: "Whether everyone may get this data, with no login. The default is false.", Example: "true"},
		{Name: EncryptionField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{EncryptionAWSKey, EncryptionOwnKey},
			Description: "The least encryption where this data is kept. " + EncryptionAWSKey + " is with a key of AWS's, which everything that rdk makes has. " + EncryptionOwnKey + " is with a key of the project's own, an encryption-key. Logs count, and so do traces that are recorded, which always have a key of AWS's. Terraform's state does too, and does not count.", Example: EncryptionOwnKey},
		{Name: MinimumTLSField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{schema.TLS12, schema.TLS13},
			Description: "The oldest version of TLS with which this data may go anywhere, in quotes. With \"1.3\" nearly everything is a finding, as AWS accepts 1.2 too.", Example: `"1.2"`},
		{Name: MaximumLogsField, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(3653),
			Description: "The most days that the logs of what handles this data are kept.", Example: "30"},
		{Name: MaximumTracesField, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(3653),
			Description: fmt.Sprintf("The most days that the traces of what handles this data are kept. AWS keeps every trace for %d days, and nobody can change that. So with less than that here, nothing that handles this data may record any.", schema.TraceRetentionDays), Example: "30"},
	}
}

func withRequired(f schema.Field) schema.Field {
	f.Required = true
	return f
}

// exceptionRegions is what is wrong with the Regions of the exception at a place.
func exceptionRegions(field string, e map[string]any) *schema.FieldError {
	field += "." + ExceptionRegions
	_, has := e[ExceptionRegions]
	about, stricter := e[ExceptionFinding] == OutsideRegions, e[ExceptionLevel] == LevelError
	switch {
	case has && !about:
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: field,
			Summary: fmt.Sprintf("%q is only for the finding %s, and this exception is for %v", field, OutsideRegions, e[ExceptionFinding]), Hint: "remove it"}
	case has && stricter:
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: field,
			Summary: fmt.Sprintf("%q accepts Regions, and the %s of the exception is %s", field, ExceptionLevel, LevelError),
			Hint:    "remove it, so that every Region outside the classification's is an error for this one, or make the level " + LevelWarning + " or " + LevelIgnore}
	case !has && about && !stricter:
		return &schema.FieldError{Code: diag.CodeMissingField, Field: field,
			Summary: fmt.Sprintf("%q is missing: an exception for %s says which Regions it accepts", field, OutsideRegions),
			Hint:    "list them, such as " + ExceptionRegions + ": [us-west-2]. For what is in no list of Regions, such as a cdn, write " + Anywhere}
	}
	return nil
}

// emptyKind is what is wrong with a kind whose levels say nothing, and finding is one to show.
func emptyKind(byKind map[string]any, finding string) *schema.FieldError {
	for _, k := range slices.Sorted(maps.Keys(byKind)) {
		if set, _ := byKind[k].(map[string]any); len(set) == 0 {
			field := FindingsByKindField + "." + k
			return &schema.FieldError{Code: diag.CodeMissingField, Field: field,
				Summary: fmt.Sprintf("%q says nothing", field),
				Hint:    "add the level of a finding, for example { " + finding + ": warning }"}
		}
	}
	return nil
}

// checkReason is what is wrong with the reason of an exception.
func checkReason(field, text string) *schema.FieldError {
	bad := func(problem, hint string) *schema.FieldError {
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: field, Summary: fmt.Sprintf("%q %s", field, problem), Hint: hint}
	}
	if found := reasons.Check(text); len(found) > 0 {
		return bad(found[0].Text, cmp.Or(found[0].Hint, "say why this is right for this one resource: the generated README shows it to whoever reviews the project"))
	}
	if reasons.Hidden(text) {
		return bad("must be one line with no control, invisible or bidirectional character", "write it again on one line")
	}
	return nil
}

func validateClassification(attrs map[string]any) *schema.FieldError {
	classes, _ := attrs[ClassificationsField].(map[string]any)
	levels, _ := attrs[FindingsField].(map[string]any)
	byKind, _ := attrs[FindingsByKindField].(map[string]any)
	if bad := emptyKind(byKind, NotClassified); bad != nil {
		return bad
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
		if bad := exceptionRegions(fmt.Sprintf("%s[%d]", ExceptionsField, i), e); bad != nil {
			return bad
		}
		field := fmt.Sprintf("%s[%d].%s", ExceptionsField, i, ExceptionReason)
		text, _ := e[ExceptionReason].(string)
		if bad := checkReason(field, text); bad != nil {
			return bad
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
const ClassificationExample = "classifications:\n  internal: { description: IDs and counts that identify nobody, regions: anywhere, can_become: [protected] }\n  protected: { description: Mail and addresses, regions: [ap-southeast-2] }"
