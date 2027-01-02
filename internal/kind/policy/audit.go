package policy

import (
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Audit is the kind of policy that says where the pipeline sends the audit report of the project, and what it does
// with the answer (DD-88).
const Audit = Prefix + "audit"

// The settings of a policy/audit: the address is of a place, and the others hold for the whole project.
const (
	AuditAddress    = "address"
	AuditWait       = "wait_seconds"
	AuditUnanswered = "when_unanswered"
)

// What a pipeline does without an answer.
const (
	UnansweredContinue = "continue"
	UnansweredStop     = "stop"
)

// auditAddress is a plain address of one web server: https, with no user, query or fragment. So it has one meaning
// for curl, for GitHub's token, which names it, and for whoever reads the policy.
const auditAddress = `^https://[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:[1-9][0-9]{0,4})?(/[A-Za-z0-9._~@+=-]+)*/?$`

var leastWait, mostWait = 10, 900

// AuditFields is what a policy/audit says of the whole project. The RdkDefault of each holds where no policy says.
func AuditFields() []schema.Field {
	return []schema.Field{
		{Name: AuditWait, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: &leastWait, Max: &mostWait, RdkDefault: 120,
			Description: "How many seconds the pipeline waits for a decision, with every try counted. The job runs all that time.", Example: "120"},
		{Name: AuditUnanswered, Type: schema.StringType, Choices: []string{UnansweredContinue, UnansweredStop},
			LessSafe: schema.LessSafeIf("audit-unanswered-continues", UnansweredContinue), RdkDefault: UnansweredContinue, RdkDefaultIn: map[string]any{naming.TypeProd: UnansweredStop},
			Description: "What the pipeline does if there is no decision in that time: stop, or continue with a warning.", Example: UnansweredStop},
	}
}

// AuditPlaceField is where reports go, as a field that would name an entry of this policy, as PlaceField is.
func AuditPlaceField() schema.Field {
	return schema.Field{Name: schema.PolicyField("place"), Type: schema.IdentifierType, EntriesIn: "places", Example: "compliance",
		Description: "The name of a place, under places in this kind of policy.",
		Entry: []schema.Field{
			{Name: AuditAddress, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Example: `"https://audit.example.com/rdk"`, Required: true,
				Pattern:     auditAddress,
				PatternHint: "an https:// address in small letters, with a path if it needs one, and with no user, ? or #, such as https://audit.example.com/rdk",
				Description: "The address that gets the reports. GitHub's token, which goes with each request, names it as its audience."},
		}}
}

// AuditKind is policy/audit.
type AuditKind struct{}

// NewAudit returns the kind policy/audit.
func NewAudit() AuditKind { return AuditKind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (AuditKind) Name() string { return Audit }

// Schema returns the field metadata.
func (AuditKind) Schema() schema.Kind {
	place := AuditPlaceField()
	all := func(schema.Field) bool { return true }
	address, _ := byType(place.Entry, true, all)
	defaults, _ := byType([]schema.Field{place}, false, all)
	whole, _ := byType(AuditFields(), false, all)
	for i, f := range AuditFields() {
		whole[i].Description = f.Description + " " + whole[i].Description
	}
	whole[0].Description += " rdk's own default is 120."
	whole[1].Description += " rdk's own default is stop for prod, and continue for the others."
	whole[1].Example = "{ default: continue, prod: stop }"
	const example = `{ address: { default: "https://audit.example.com/rdk" } }`
	return schema.Kind{
		Name:        Audit,
		Description: "Where the pipeline sends the audit report of the project, and what it does with the answer. The system at that address can refuse a deployment before anything changes. Without a place, nothing is sent.",
		Data:        schema.HandlesNoData,
		Validate: func(attrs map[string]any) *schema.FieldError {
			return validateWhole(attrs, place, example, []wholeSetting{{AuditWait, "{ default: 120 }"}, {AuditUnanswered, "{ default: continue, prod: stop }"}})
		},
		Fields: append([]schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "audit"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     "Where our audit reports go"},
			{Name: place.EntriesIn, Type: schema.MapType,
				Description: "The places that reports can go to, by the names that you choose. rdk makes no receiver: its README says what one has to do.",
				Example:     "{ compliance: " + example + " }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: address,
					Description: "One place.", Example: example}},
			{Name: "defaults", Type: schema.ObjectType, Fields: defaults,
				Description: "Which place the reports go to. Without one, nothing is sent.",
				Example:     "{ place: { default: compliance } }"},
		}, whole...),
	}
}
