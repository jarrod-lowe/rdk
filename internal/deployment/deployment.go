// Package deployment is the deployment file: the data that says where one
// deployment of the shared definitions runs (its repository's ids, account
// numbers, regions, reviewers and state prefix), kept apart from the
// definitions, which say what exists. Each file is
// rdk/deployments/<host>/<owner>/<repo>.yaml, and its path is the repository's
// identity. This package owns the path rules, the schema, loading, and the
// checks of one file against the definitions. Nothing in rdk reads it yet.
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
