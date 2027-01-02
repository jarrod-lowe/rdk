package policy

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/reasons"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Schemas is the kind of policy that says how strict rdk is about connections, and the other places, that could name a schema
// and name none (DD-89). Its findings have levels as those of a policy/data-classification do, which internal/classification
// works out.
const Schemas = Prefix + "schemas"

// NoSchema is the finding for a place that could name a schema, and names none.
const NoSchema = "no_schema"

// SchemaFindings are all the findings of a policy/schemas.
var SchemaFindings = []Finding{
	{NoSchema, LevelIgnore, "A connection, or another place that can name a schema, names none.", ""},
}

// What the audit report calls a level that makes less of a finding than the rest of the project, or a shared policy, does: one
// for the project or a kind, and one for a resource. rdk's own level is nothing at all, so none is lower than that.
const (
	NoSchemaLowered  = "no-schema-lowered"
	NoSchemaAccepted = "no-schema-accepted"
)

// SchemasKind is policy/schemas.
type SchemasKind struct{}

// NewSchemas returns the kind policy/schemas.
func NewSchemas() SchemasKind { return SchemasKind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (SchemasKind) Name() string { return Schemas }

// Schema returns the field metadata.
func (SchemasKind) Schema() schema.Kind {
	level := levelField(NoSchema, SchemaFindings[0].Description+" The default is "+LevelIgnore+".")
	level.LessSafe = schema.LessSafeIf(NoSchemaLowered, LevelWarning, LevelIgnore)
	exceptionLevel := levelField(ExceptionLevel, "What it is for this resource: an error, a warning, or nothing at all.")
	exceptionLevel.Required = true
	const exception = "{ resource: old-jobs, finding: no_schema, level: ignore, reason: It is replaced next month }"
	return schema.Kind{
		Name:        Schemas,
		Description: "How strict rdk is about a schema for everything that is sent: whether a connection, or another place that can name a schema, may name none. Each side of a connection is looked at by itself. Several files add up.",
		Data:        schema.HandlesNoData,
		Validate:    validateSchemas,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "our-schemas"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     "Every message has a schema"},
			{Name: FindingsField, Type: schema.ObjectType, Fields: []schema.Field{level},
				Description: "How strict rdk is in the whole project: whether the finding is an error, a warning, or nothing at all (ignore).",
				Example:     "{ no_schema: error }"},
			{Name: FindingsByKindField, Type: schema.MapType, KeyPattern: `^[a-z][a-z0-9-]*$`, KeyPatternHint: "the name of a kind, such as stepfunction",
				Description: "The same for the definitions of one kind, by the name of the kind. It is that of the definition that names no schema, such as the one with the connection. It comes before what holds for the whole project.",
				Example:     "{ stepfunction: { no_schema: warning } }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: []schema.Field{level},
					Description: "The levels for one kind.", Example: "{ no_schema: warning }"}},
			// Only one that makes less of the finding than the rest of the project does (classification.SchemaRules.Lowered).
			{Name: ExceptionsField, Type: schema.ListType, LessSafe: schema.LessSafeIfGiven(NoSchemaAccepted),
				Description: "The same for one resource, with a reason. It comes before both of the others. One that is not needed is an error, so that none is left behind. A policy that several repositories share cannot have any.",
				Example:     "[" + exception + "]",
				Item: &schema.Field{Type: schema.ObjectType, Description: "One exception.", Example: exception,
					Fields: []schema.Field{
						{Name: ExceptionResource, Type: schema.IdentifierType, Link: schema.LinkNoData, Required: true,
							Description: "The name of the resource that names no schema.", Example: "old-jobs"},
						{Name: ExceptionFinding, Type: schema.StringType, Required: true, Choices: []string{NoSchema},
							Description: "Which finding: " + NoSchema + ".", Example: NoSchema},
						exceptionLevel,
						{Name: ExceptionReason, Type: schema.StringType, Required: true,
							Description: fmt.Sprintf("Why it is right for this one, in %d to %d characters. The generated README shows it.", reasons.Min, reasons.Max),
							Example:     "It is replaced next month"},
					}}},
		},
	}
}

func validateSchemas(attrs map[string]any) *schema.FieldError {
	levels, _ := attrs[FindingsField].(map[string]any)
	byKind, _ := attrs[FindingsByKindField].(map[string]any)
	if bad := emptyKind(byKind, NoSchema); bad != nil {
		return bad
	}
	exceptions, _ := attrs[ExceptionsField].([]map[string]any)
	for i, e := range exceptions {
		text, _ := e[ExceptionReason].(string)
		if bad := checkReason(fmt.Sprintf("%s[%d].%s", ExceptionsField, i, ExceptionReason), text); bad != nil {
			return bad
		}
	}
	if len(levels) == 0 && len(byKind) == 0 && len(exceptions) == 0 {
		return &schema.FieldError{Code: diag.CodeMissingField, Field: FindingsField,
			Summary: "the policy has no " + FindingsField + ", no " + FindingsByKindField + " and no " + ExceptionsField + ", so it says nothing",
			Hint:    "add one, for example\n" + FindingsField + ":\n  " + NoSchema + ": " + LevelError}
	}
	return nil
}
