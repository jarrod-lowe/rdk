package deployment

import (
	"fmt"
	"path"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
)

// Output is the generated JSON file for one deployment: its resolved data, for
// the pipeline and the scripts to read with jq. Struct fields are declared in
// key order and every map is sorted by encoding/json, so the encoding does not
// depend on the order anything was built in. No slice or map is ever nil.
type Output struct {
	// AccountStacks is, per account name and region, the account stack's
	// parameters with and without the OIDC provider.
	AccountStacks map[string]map[string]AccountStack `json:"account_stacks"`
	Accounts      map[string]string                  `json:"accounts"` // account name to number
	Environments  map[string]OutputEnvironment       `json:"environments"`
	OwnerID       string                             `json:"owner_id"`
	Repository    string                             `json:"repository"` // owner/name
	RepositoryID  string                             `json:"repository_id"`
	StatePrefix   string                             `json:"state_prefix"`
	StateProfile  string                             `json:"state_profile"` // the tag, name@version
}

// AccountStack is one account stack's parameters in one region.
type AccountStack struct {
	WithOIDCProvider    map[string]string `json:"with_oidc_provider"`
	WithoutOIDCProvider map[string]string `json:"without_oidc_provider"`
}

// OutputEnvironment is one environment's resolved data.
type OutputEnvironment struct {
	Account      string `json:"account"`
	AccountName  string `json:"account_name"`
	AlarmTopic   string `json:"alarm_topic"` // always a full ARN
	ApplyRoleARN string `json:"apply_role_arn"`
	// DNSZones is each zone by the name of its definition, with the full names in use.
	DNSZones        map[string]OutputZone `json:"dns_zones"`
	PlanRoleARN     string                `json:"plan_role_arn"`
	Region          string                `json:"region"`
	Reviewers       []string              `json:"reviewers"`
	StackParameters map[string]string     `json:"stack_parameters"` // the roles stack's
	StateBucket     string                `json:"state_bucket"`
}

// ManagedPath is the output's path under the managed directory:
// deployments/<host>/<owner>/<repo>.json.
func (d Deployment) ManagedPath() string {
	return path.Join("deployments", d.Path.String()+".json")
}

// Output resolves the deployment into its JSON document. project is the
// definitions' project name and names the table of physical names, from which
// the roles' and stack's names come: a missing one is an error naming the
// environment.
func (d Deployment) Output(project string, names naming.Table) (Output, error) {
	profile, ok := bootstrap.ProfileTag(d.StateProfile)
	if !ok {
		return Output{}, fmt.Errorf("deployment %s: unknown state profile %q", d.Path, d.StateProfile)
	}
	out := Output{
		AccountStacks: map[string]map[string]AccountStack{},
		Accounts:      map[string]string{},
		Environments:  map[string]OutputEnvironment{},
		OwnerID:       d.OwnerID, Repository: d.Path.Repository(), RepositoryID: d.RepositoryID,
		StatePrefix: d.StatePrefix, StateProfile: profile,
	}
	for name, number := range d.Accounts {
		out.Accounts[name] = number
	}
	spec := bootstrap.Spec{
		Project: project, Repository: d.Path.Repository(), RepositoryID: d.RepositoryID,
		RepositoryOwnerID: d.OwnerID, StatePrefix: d.StatePrefix, Profile: d.StateProfile,
	}
	// A deployment with no ids lists nothing to deploy (rdk apply refuses one
	// that does), so its roles need no trust policy. Its JSON then holds empty
	// ids, which the pipeline and the scripts refuse where they need them.
	if d.RepositoryID != "" || d.OwnerID != "" || len(d.Environments) > 0 {
		if err := bootstrap.CheckDeployment(spec); err != nil {
			return Output{}, fmt.Errorf("deployment %s: %w", d.Path, err)
		}
	}
	for envName, e := range d.Environments {
		env := bootstrap.Environment{Environment: naming.Environment{Name: envName, Account: e.Account, Region: e.Region}}
		if err := env.FillNames(names); err != nil {
			return Output{}, fmt.Errorf("deployment %s: %w", d.Path, err)
		}
		reviewers := slices.Clone(e.Reviewers)
		slices.Sort(reviewers)
		if reviewers == nil {
			reviewers = []string{}
		}
		out.Environments[envName] = OutputEnvironment{
			Account: e.Account, AccountName: e.AccountName,
			AlarmTopic:   alarmTopic(e),
			DNSZones:     outputZones(e),
			ApplyRoleARN: pipeline.RoleARN(e.Region, e.Account, env.ApplyRole),
			PlanRoleARN:  pipeline.RoleARN(e.Region, e.Account, env.PlanRole),
			Region:       e.Region,
			Reviewers:    reviewers,
			// SEAM (DD-55): DNSStackParameters(e) has the values of the roles stack's DnsZoneArns, DnsNames,
			// DnsProofNames, CertificateNames, DnsReadRoles, DnsWriteRoles and DnsZoneIds. They go in here
			// once bootstrap.RolesParametersMap and roles.yaml have those parameters.
			StackParameters: bootstrap.RolesParametersMap(spec, env),
			StateBucket:     bootstrap.StateBucketName(d.StatePrefix, e.Account, e.Region),
		}
		if out.AccountStacks[e.AccountName] == nil {
			out.AccountStacks[e.AccountName] = map[string]AccountStack{}
		}
		out.AccountStacks[e.AccountName][e.Region] = AccountStack{
			WithOIDCProvider:    bootstrap.AccountParametersMap(spec, true),
			WithoutOIDCProvider: bootstrap.AccountParametersMap(spec, false),
		}
	}
	return out, nil
}

// alarmTopic is the ARN of the SNS topic that an environment's alarms go to: the one that the
// deployment file names, or the one that bootstrap.sh makes in the account and region.
func alarmTopic(e DeployedEnvironment) string {
	if e.AlarmTopic != "" {
		return e.AlarmTopic
	}
	return fmt.Sprintf("arn:%s:sns:%s:%s:%s", pipeline.Partition(e.Region), e.Region, e.Account, naming.AlarmTopic)
}
