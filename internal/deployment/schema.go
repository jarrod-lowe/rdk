package deployment

import (
	"github.com/jarrod-lowe/rdk/internal/bootstrap"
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

// The types of a zone (DD-55): how the pipeline reaches it.
const (
	ZoneRoute53 = bootstrap.ZoneRoute53
	ZoneManaged = bootstrap.ZoneManaged
	ZoneByRole  = bootstrap.ZoneByRole
	ZoneNone    = bootstrap.ZoneNone
)

// maxDomain is the longest name in DNS, written without a dot at the end.
const maxDomain = 253

// MaxReviewers is GitHub's limit on required reviewers per environment.
const MaxReviewers = 6

// idPattern is a GitHub numeric id: digits, no leading zero.
const idPattern = ghrepo.IDPattern

const (
	regionPattern = `^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`
	// alarmTopicPattern leaves no room for a topic that ends in .fifo, which CloudWatch
	// cannot send to, nor for the ARN of a subscription.
	alarmTopicPattern = `^arn:aws[a-z-]*:sns:[a-z0-9-]+:[0-9]{12}:[A-Za-z0-9_-]{1,256}$`
	// zoneIDPattern is a Route 53 hosted zone's ID, without /hostedzone/ before it.
	zoneIDPattern = `^Z[A-Z0-9]{1,31}$`
	// roleARNPattern leaves out a role of AWS's own services, which nobody can assume.
	roleARNPattern  = `^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=.@_/-]+$`
	domainPattern   = `^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`
	domainHint      = "a domain name in lowercase letters, digits, dashes and dots, with no dot at the end, such as example.com"
	reviewerPattern = `^[A-Za-z0-9](?:-?[A-Za-z0-9])*(?:/[A-Za-z0-9][A-Za-z0-9_.-]*)?$`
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
					Description: "One environment's region, reviewers, topic for alarms and domains.",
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
						{Name: "dns_zones", Type: schema.MapType,
							Description: "What each zone is in this environment, by the name of its definition (kind: dns-zone). The file must have an entry for every zone defined, and no others.",
							Example:     "{ main: { type: route53, domain: test.example.com } }",
							Item:        zoneField()},
					}}},
		},
	}
}

// zoneField is one zone in one environment. Which settings go with which type is checkZones' to say.
func zoneField() *schema.Field {
	role := func(name, does, example string) schema.Field {
		return schema.Field{Name: name, Type: schema.StringType, Pattern: roleARNPattern,
			PatternHint: "the ARN of an IAM role without a comma in its name, such as " + example,
			Description: "For the type by-role: the ARN of the role that " + does + " the zone. It cannot be the other one, nor a role that this project makes.",
			Example:     example}
	}
	domain := func(description, example string) schema.Field {
		return schema.Field{Name: "domain", Type: schema.StringType, MaxLen: maxDomain, Pattern: domainPattern, PatternHint: domainHint, Description: description, Example: example}
	}
	name := domain("One full name.", "signin.example.com")
	name.Name, name.Required = "", true
	return &schema.Field{Type: schema.ObjectType,
		Description: "One zone in this environment.",
		Example:     "{ type: route53, domain: test.example.com }",
		Fields: []schema.Field{
			{Name: "type", Type: schema.StringType, Required: true, Choices: []string{ZoneRoute53, ZoneManaged, ZoneByRole, ZoneNone},
				Description: "What the zone is. route53 is a Route 53 zone that is there in the environment's own account, managed one that bootstrap.sh makes there, and by-role one that is reached through two roles, usually in another account. none is no domain: AWS's own addresses stay, and rdk apply says so each time.",
				Example:     ZoneRoute53},
			domain("What the names end in: a name asked for as login is then login.<domain>. It is the zone's own name, or, but for managed, one inside it. The types route53, managed and by-role need it.", "test.example.com"),
			{Name: "zone_id", Type: schema.StringType, Pattern: zoneIDPattern,
				PatternHint: "the ID of a Route 53 hosted zone, such as Z0123456789ABCDEFGHIJ",
				Description: "The zone's ID in Route 53. For route53 only if bootstrap.sh finds several zones. For by-role always, unless rdk's own template made the two roles.",
				Example:     "Z0123456789ABCDEFGHIJ"},
			role("read_role", "a plan uses to read", "arn:aws:iam::111122223333:role/dns-read"),
			role("write_role", "a deployment uses to change", "arn:aws:iam::111122223333:role/dns-write"),
			{Name: "names", Type: schema.MapType,
				Description: "Full names that do not follow the pattern, by the name that was asked for.",
				Example:     "{ login: signin.example.com }",
				Item:        &name},
		}}
}
