// Package deployment is the deployment file: the data that says where one
// deployment of the shared definitions runs (its repository's ids, account
// numbers, regions, reviewers and state prefix), kept apart from the
// definitions, which say what exists. Each file is
// rdk/deployments/<host>/<owner>/<repo>.yaml, and its path is the repository's
// identity. This package owns the path rules, the schema, loading, and the
// checks of one file against the definitions. rdk apply loads every file, checks
// each on its own and all of them together (CheckAcross), and generates one JSON
// file for each (Output).
package deployment

// DefaultDir is the deployments directory, relative to the repository root.
const DefaultDir = "rdk/deployments"

// Path is a deployment file's path under the deployments directory, which is
// the repository's identity: host, owner and name in the platform's exact
// capitalisation (the trust policies compare the names case-sensitively).
type Path struct {
	Host, Owner, Name string
}

// String is the repository as host/owner/name.
func (p Path) String() string { return p.Host + "/" + p.Owner + "/" + p.Name }

// Rel is the file's path under the deployments directory.
func (p Path) Rel() string { return p.String() + ".yaml" }

// Environment is one environment's data.
type Environment struct {
	Region    string
	Reviewers []string // never nil
	// AlarmTopic is the ARN of the SNS topic that alarms go to, or empty if there is none.
	AlarmTopic string
	// DNSZones is what each zone is here, by the name of its definition. Never nil in a file.
	DNSZones map[string]DNSZone
}

// DNSZone is what one zone is in one environment (DD-55). What a type does not have is empty.
type DNSZone struct {
	Type, Domain, ZoneID, ReadRole, WriteRole string
	// Names is full names by the name asked for: in a file, those it gives, and in a
	// Deployment, that of each name in use.
	Names map[string]string
	// NeedAddressAbove is, in a Deployment, the full names whose name above has to have an address
	// first, and does not get it from this zone.
	NeedAddressAbove []string
}

// File is one parsed, schema-validated deployment file. It has not been
// checked against the definitions: see Check.
type File struct {
	Path         Path
	File         string // repo-relative path, for messages
	RepositoryID string
	OwnerID      string
	StatePrefix  string
	StateProfile string
	Accounts     map[string]string      // account name to 12-digit number; never nil
	Environments map[string]Environment // environment name to its data; never nil
}

// Repository is the repository as owner/name in GitHub's capitalisation, or
// empty when the path has neither.
func (p Path) Repository() string {
	if p.Owner == "" && p.Name == "" {
		return ""
	}
	return p.Owner + "/" + p.Name
}

// DeployedEnvironment is one environment's data in a deployment: the account
// it deploys to (the name the deployment gives it and its number), its region
// and who must approve a production deployment.
type DeployedEnvironment struct {
	AccountName string
	Account     string // 12-digit number
	Region      string
	Reviewers   []string // never nil
	AlarmTopic  string   // the ARN of the SNS topic for alarms, or empty if there is none
	DNSZones    map[string]DNSZone
	File        string // repo-relative file that holds this data, for messages
}

// Deployment is where one deployment of the shared definitions runs, resolved
// and ready for generation: the repository's identity and ids, the state
// bucket's prefix and profile, the accounts by name, and each environment's
// data by environment name. Generation reads this and nothing per-deployment
// from the definitions.
type Deployment struct {
	Path         Path
	File         string // repo-relative file that holds the deployment's own settings, for messages
	RepositoryID string
	OwnerID      string
	StatePrefix  string
	StateProfile string            // the state profile's name
	Accounts     map[string]string // account name to 12-digit number
	Environments map[string]DeployedEnvironment
}
