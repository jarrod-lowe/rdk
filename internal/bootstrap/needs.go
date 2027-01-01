// Package bootstrap renders the CloudFormation, parameters, script and README
// that let a person with admin credentials prepare an AWS account for rdk's
// pipeline: a shared Terraform state bucket, the GitHub OIDC provider, and a
// plan role and an apply role for each environment. It does no I/O of its own:
// it adds files to a repofs.FileSet, so its output is deterministic and
// independent of the order the environments are given in (DD-1).
package bootstrap

import "github.com/jarrod-lowe/rdk/internal/naming"

// Resource is the reserved pseudo-resource name under which rdk asks the
// naming policy for its own names. parse refuses a definition of this name, so
// the names asked for here share the namespace of resources without a user
// being able to take it; one that merely collides ("rdk-plan") is reported as
// a name clash like any other.
const Resource = "rdk"

// The module-input names rdk's own names are recorded under in the names
// table. Nothing consumes them as inputs (the roles take them as stack
// parameters); they are the table's keys.
const (
	InputPlanRole  = "plan_role_name"
	InputApplyRole = "apply_role_name"
	InputBoundary  = "role_boundary_name"
	InputRead      = "read_policy_name"
	InputDeploy    = "deploy_policy_name"
	InputWeb       = "web_policy_name"
	InputEvents    = "events_policy_name"
	InputSettings  = "settings_policy_name"
	InputServices  = "services_policy_name"
	InputStack     = "stack_name"
	// InputRolePath is the policy's answer to RolePath, not a Need.
	InputRolePath = "role_path"
	// InputParameterPath is its answer to ParameterPath.
	InputParameterPath = "parameter_path"
	// InputPublishedPath and InputProjectPublishedPath are its answers to the methods of those names.
	InputPublishedPath        = "published_path"
	InputProjectPublishedPath = "project_published_path"
)

// The tags that say which project and environment a resource belongs to. The
// generated provider puts them on everything it creates, and the roles
// template's conditions compare them (DD-21). The roles carry them too, for the
// state bucket's policy.
const (
	TagProject     = "rdk:project"
	TagEnvironment = "rdk:environment"
)

// Needs lists the names rdk itself needs in env: the plan role, the apply role,
// the permissions boundary of every role the modules create, the two policies of what
// both roles may read, the four policies with the rest of what the apply role may do,
// and the roles stack. It is a provider beside the kinds rather than a kind: it
// has no definition, schema or module, and a kind registry entry would let a
// definition of it be written. Roles are Flat names of at most 64 characters
// (IAM's limit); a managed policy's name and a stack's may be 128. The roles live in IAM's account-wide
// namespace, shared with every other kind's roles, so a clash with a Lambda's
// execution role is found; the stack is in its account and region's own.
func Needs(env naming.Environment) ([]naming.Need, error) {
	role, err := naming.AWS("iam-role", env.Account)
	if err != nil {
		return nil, err
	}
	policy, err := naming.AWS("iam-policy", env.Account)
	if err != nil {
		return nil, err
	}
	stack, err := naming.AWS("cloudformation-stack", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	roleShape := naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}
	return []naming.Need{
		{Input: InputPlanRole, Label: "plan role", Namespace: role, Qualifier: "plan", Shape: roleShape},
		{Input: InputApplyRole, Label: "apply role", Namespace: role, Qualifier: "apply", Shape: roleShape},
		{Input: InputBoundary, Label: "permissions boundary", Namespace: policy, Qualifier: "boundary",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 128}},
		{Input: InputRead, Label: "read policy", Namespace: policy, Qualifier: "read",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 128}},
		{Input: InputDeploy, Label: "deploy policy", Namespace: policy, Qualifier: "deploy",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 128}},
		{Input: InputWeb, Label: "web policy", Namespace: policy, Qualifier: "web",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 128}},
		{Input: InputEvents, Label: "events policy", Namespace: policy, Qualifier: "events",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 128}},
		{Input: InputSettings, Label: "settings policy", Namespace: policy, Qualifier: "settings",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 128}},
		{Input: InputServices, Label: "services policy", Namespace: policy, Qualifier: "services",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 128}},
		{Input: InputStack, Label: "bootstrap stack", Namespace: stack, Qualifier: "bootstrap",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 128}},
	}, nil
}

// UnsupportedRegions are the regions where AWS does not offer S3's account
// regional namespace, so the state bucket (StateBucketName) cannot be created
// and rdk cannot deploy. It lists the exceptions, not the regions that work, so
// a new region needs no rdk release. From the S3 user guide, "Namespaces for
// general purpose buckets", December 2026.
var UnsupportedRegions = []string{"me-central-1", "me-south-1"}

// StateBucketName is the shared state bucket's name: <prefix>-<account>-
// <region>-an, the "-an" marking S3's account regional namespace. The one
// place the shape is written down; CloudFormation builds the same name from the
// template's own pseudo-parameters, and a test keeps the two equal.
func StateBucketName(prefix, account, region string) string {
	return prefix + "-" + account + "-" + region + "-an"
}

// StateBucketNamespace is the namespace the state bucket's name is in: S3's
// account regional one, the same as every account-local bucket's there.
func StateBucketNamespace(account, region string) (string, error) {
	return naming.AWS("s3-bucket", account, region)
}

// ReservedBucketPrefixes are the prefixes S3 does not allow a general purpose
// bucket name to start with (the bucket naming rules). Its reserved suffixes
// cannot apply: the state bucket's name always ends "-an".
var ReservedBucketPrefixes = []string{"xn--", "sthree-", "amzn-s3-demo-"}

// NamePrefix is what the physical name of everything rdk deploys in an
// environment must begin with, for each style of name: roles.yaml writes it into
// the apply role's permissions and the boundary. It is the default naming
// policy's, and not yet the policy's to choose (docs/backlog.md), so rdk apply
// refuses a policy that makes other names.
func NamePrefix(project, environment string, style naming.Style) string {
	if style == naming.Path {
		return "/" + project + "/" + environment + "/"
	}
	return project + "-" + environment + "-"
}
