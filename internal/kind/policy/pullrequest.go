package policy

import (
	"fmt"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// PullRequest is the kind of policy that says what the pipeline does in a pull request about who approves
// production (DD-87). The pipeline's own check before it deploys to production is not for a policy to change.
const PullRequest = Prefix + "pull-request"

// What a policy can say of a pull request with something wrong.
const (
	PullRequestWarn = "warn"
	PullRequestFail = "fail"
)

// The settings of a policy/pull-request.
const (
	MissingReviewers   = "missing_reviewers"
	DifferentReviewers = "different_reviewers"
)

// PullRequestFields is what a pull request can warn of or fail for. RdkDefault holds where no policy says.
func PullRequestFields() []schema.Field {
	choices := []string{PullRequestWarn, PullRequestFail}
	return []schema.Field{
		{Name: MissingReviewers, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: choices, RdkDefault: PullRequestWarn, Example: PullRequestFail,
			Description: "What a pull request does if the deployment file lists reviewers for a production environment, and GitHub has no such environment or no required reviewers for it. A deployment to production is then refused, whatever this says."},
		{Name: DifferentReviewers, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: choices, RdkDefault: PullRequestWarn, Example: PullRequestFail,
			Description: "What a pull request does if GitHub asks other people to approve a production environment than the deployment file lists. A deployment to production then waits for one of GitHub's."},
	}
}

// PullRequestKind is policy/pull-request.
type PullRequestKind struct{}

// NewPullRequest returns the kind policy/pull-request.
func NewPullRequest() PullRequestKind { return PullRequestKind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (PullRequestKind) Name() string { return PullRequest }

// Schema returns the field metadata.
func (PullRequestKind) Schema() schema.Kind {
	fields := []schema.Field{
		{Name: "name", Type: schema.IdentifierType, Required: true,
			Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
			Example:     "pull-requests"},
		{Name: "description", Type: schema.StringType, Required: true,
			Description: "What this policy is for.",
			Example:     "No merge while production has no reviewers"},
	}
	for _, f := range PullRequestFields() {
		item := f
		item.RdkDefault = nil
		fields = append(fields, schema.Field{Name: f.Name, Type: schema.MapType, LessSafe: schema.NoneLessSafe, Item: &item,
			Description: f.Description + " It is " + PullRequestWarn + " or " + PullRequestFail + ", for the type " + naming.TypeProd + ", the only one with reviewers. Where nothing is said it is " + PullRequestWarn + ".",
			Example:     pullRequestExample})
	}
	return schema.Kind{
		Name:        PullRequest,
		Description: "What a pull request does when production's reviewers are not set up on GitHub as the deployment file has them: it warns, or it fails.",
		Data:        schema.HandlesNoData,
		Validate:    validatePullRequest,
		Fields:      fields,
	}
}

const pullRequestExample = "{ " + naming.TypeProd + ": " + PullRequestFail + " }"

// validatePullRequest refuses a policy that says nothing, and a value for a type of environment that has no
// reviewers, as that would do nothing.
func validatePullRequest(attrs map[string]any) *schema.FieldError {
	says := false
	for _, f := range PullRequestFields() {
		values, given := attrs[f.Name]
		if !given {
			continue
		}
		byType, _ := values.(map[string]any)
		if len(byType) == 0 {
			return noValue(f.Name)
		}
		says = true
		for _, typ := range slices.Sorted(maps.Keys(byType)) {
			if typ == naming.TypeDev || typ == naming.TypeStage {
				return &schema.FieldError{Code: diag.CodePolicyEntryUnused, Field: f.Name + "." + typ,
					Summary: fmt.Sprintf("%q does nothing: an environment of the type %s has no reviewers", f.Name+"."+typ, typ),
					Hint:    fmt.Sprintf("remove it. Only the type %s has reviewers, for example %s: %s", naming.TypeProd, f.Name, pullRequestExample)}
			}
		}
	}
	if says {
		return nil
	}
	return &schema.FieldError{Code: diag.CodeMissingField, Field: MissingReviewers,
		Summary: fmt.Sprintf("the policy has no %s and no %s, so it says nothing", MissingReviewers, DifferentReviewers),
		Hint:    "add one, for example " + MissingReviewers + ": " + pullRequestExample}
}
