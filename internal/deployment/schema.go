package deployment

import (
	"github.com/jarrod-lowe/rdk/internal/ghrepo"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// DefaultStatePrefix is the state bucket's name prefix when the file does not
// set one. It is the schema's default and the one place it is spelt.
const DefaultStatePrefix = "rdk-terraform-state"

// DefaultStateProfile is the state bucket's profile when the file does not set
// one. It is the schema's default and the one place it is spelt; standard is
// the only profile so far.
const DefaultStateProfile = "standard"

// MaxReviewers is GitHub's limit on required reviewers per environment.
const MaxReviewers = 6

// idPattern is a GitHub numeric id: digits, no leading zero.
const idPattern = ghrepo.IDPattern

const (
	regionPattern = `^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`
	// alarmTopicPattern leaves no room for a topic that ends in .fifo, which CloudWatch
	// cannot send to, nor for the ARN of a subscription.
	alarmTopicPattern = `^arn:aws[a-z-]*:sns:[a-z0-9-]+:[0-9]{12}:[A-Za-z0-9_-]{1,256}$`
	reviewerPattern   = `^[A-Za-z0-9](?:-?[A-Za-z0-9])*(?:/[A-Za-z0-9][A-Za-z0-9_.-]*)?$`
)

// Schema returns the deployment file's field metadata. Like a kind's, it is
// described (DD-13) so an authoring aid can project it.
func Schema() schema.Kind {
	return schema.Kind{
		Name:        "deployment",
		Description: "Where one deployment of the shared definitions runs: the repository's ids, the AWS account numbers, each environment's region and reviewers, and the state bucket's prefix. One file per repository, at rdk/deployments/<host>/<owner>/<repo>.yaml; the path says which repository, so the file does not repeat it.",
		Fields: []schema.Field{
			{Name: "github", Type: schema.ObjectType,
				Description: "The repository's GitHub ids, which its immutable OIDC subjects name. rdk init fills them in when it can. Needed as soon as the file lists an account or an environment (rdk apply refuses it otherwise); a file with neither may leave the block out. When given, both ids are required.",
				Example:     `{ repository_id: "1508062318", owner_id: "41766555" }`,
				Fields: []schema.Field{
					{Name: "repository_id", Type: schema.StringType, Required: true, RejectNumber: true,
						Pattern:     idPattern,
						PatternHint: "GitHub's numeric repository id, written in quotes",
						Description: "GitHub's numeric id of the repository, in quotes. GitHub's immutable OIDC subjects name the repository and its owner by id as well as by name, and the deployment roles trust exactly that form. Look it up with: gh api repos/<owner>/<name> --jq .id.",
						Example:     `"1508062318"`},
					{Name: "owner_id", Type: schema.StringType, Required: true, RejectNumber: true,
						Pattern:     idPattern,
						PatternHint: "GitHub's numeric owner id, written in quotes",
						Description: "GitHub's numeric id of the repository's owner (the user or organisation), in quotes, for the same immutable OIDC subjects. Look it up with: gh api repos/<owner>/<name> --jq .owner.id.",
						Example:     `"41766555"`},
				}},
			{Name: "aws", Type: schema.ObjectType,
				Description: "This deployment's AWS settings. Every setting has a default or may be empty, so the block can be left out.",
				Example:     `{ state_prefix: rdk-terraform-state, accounts: { workloads-dev: "111111111111" } }`,
				Fields: []schema.Field{
					{Name: "state_prefix", Type: schema.IdentifierType, Default: DefaultStatePrefix,
						Description: "The start of the state bucket's name, a resource name. The bucket is <prefix>-<account>-<region>-an, which must fit in 63 characters, so a longer prefix may not fit in every region.",
						Example:     "rdk-terraform-state"},
					{Name: "state_profile", Type: schema.StringType, Choices: []string{DefaultStateProfile}, Default: DefaultStateProfile,
						Description: "How the state bucket is configured. standard is versioned and encrypted with public access blocked, and expires old versions after 90 days; it is the only choice so far.",
						Example:     "standard"},
					{Name: "accounts", Type: schema.MapType,
						Description: "The 12-digit AWS account number of each account name that an environment definition uses (its account field). The file must give a number for every account name in use, and no others. Two names may share a number.",
						Example:     `{ workloads-dev: "111111111111", workloads-prod: "111111111112" }`,
						Item: &schema.Field{Type: schema.StringType, Required: true, RejectNumber: true,
							Pattern:     `^[0-9]{12}$`,
							PatternHint: "exactly 12 digits, written in quotes",
							Description: "An AWS account number, in quotes so YAML keeps leading zeros. The provider refuses to apply an environment to any other account.",
							Example:     `"123456789012"`}},
				}},
			{Name: "environments", Type: schema.MapType,
				Description: "The data of each environment, by environment name. The file must have an entry for every environment defined, and no others.",
				Example:     "{ dev: { region: ap-southeast-2 }, prod: { region: ap-southeast-2, reviewers: [alice] } }",
				Item: &schema.Field{Type: schema.ObjectType,
					Description: "One environment's region, reviewers and topic for alarms.",
					Example:     "{ region: ap-southeast-2, reviewers: [alice] }",
					Fields: []schema.Field{
						{Name: "region", Type: schema.StringType, Required: true,
							Pattern:     regionPattern,
							MaxLen:      naming.MaxRegionLength,
							PatternHint: "an AWS region code such as ap-southeast-2",
							Description: "The AWS region code this environment deploys to. Checked by shape rather than against a list, so new regions work without an rdk release, except that two are refused (me-south-1 and me-central-1, where the state bucket cannot be created) and a code may have at most 14 characters. Each deployment chooses its own.",
							Example:     "ap-southeast-2"},
						// The pattern is a GitHub user (alphanumerics with
						// single hyphens) or org/team-slug.
						{Name: "reviewers", Type: schema.ListType, Unique: true, UniqueFold: true, MaxItems: MaxReviewers,
							Item: &schema.Field{Type: schema.StringType, Required: true, RejectNumber: true,
								Pattern:     reviewerPattern,
								PatternHint: "a GitHub user, or an organisation and team joined by a slash",
								Description: "A GitHub user or org/team that must approve a deployment to this environment.",
								Example:     "acme-org/platform"},
							Description: "Who must approve a deployment to this environment: GitHub users, or teams written org/team. Takes effect only on production environments; at most 6, GitHub's limit; no repeats (case is ignored, as GitHub's names are).",
							Example:     "[acme-org/platform]"},
						{Name: "alarm_topic", Type: schema.StringType,
							Pattern:     alarmTopicPattern,
							PatternHint: "the ARN of a standard SNS topic, such as arn:aws:sns:ap-southeast-2:111111111111:on-call; a FIFO topic cannot get alarms",
							Description: "The ARN of the SNS topic that this environment's alarms go to. It must be a standard topic in the environment's own region, and can be in another account, whose owner then has to let CloudWatch in this account publish to it. rdk makes no topic: the README.md of the account in rdk-managed/bootstrap/ has the commands. It is needed if the project has alarms, unless a policy/alarms stops their messages for this type of environment.",
							Example:     "arn:aws:sns:ap-southeast-2:111111111111:on-call"},
					}}},
		},
	}
}
