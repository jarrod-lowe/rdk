package bootstrap

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"text/template"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

//go:embed static/roles.yaml
var rolesTemplate []byte

//go:embed static/account.yaml.tmpl
var accountTemplate string

// templateHashPlaceholder stands, in the embedded roles.yaml, for the hash of
// that file. Hashing the source with the placeholder in it means the hash does
// not depend on itself.
const templateHashPlaceholder = "@TEMPLATE_SHA256@"

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RolesTemplateSHA256 identifies this rdk's roles template. The generated
// roles.yaml carries it as the TemplateSha256 output, and the pipeline's
// bootstrap check compares it with the deployed stack's, which survives
// CloudFormation's re-serialisation of the template where a text comparison
// would not.
func RolesTemplateSHA256() string { return hashOf(rolesTemplate) }

// ProfileTag is the rdk:state-profile tag value (name@version) this rdk writes
// for the named profile.
func ProfileTag(name string) (string, bool) {
	p, ok := latest(name)
	if !ok {
		return "", false
	}
	return p.Name + "@" + p.Version, true
}

// Dir is where bootstrap files go, relative to the managed directory. One
// subdirectory per account follows.
const Dir = "bootstrap"

// Environment is one environment and the names the naming policy gave its
// roles and stack.
type Environment struct {
	naming.Environment
	PlanRole, ApplyRole, Stack string
	// Reviewers is who must approve a production deployment (users and
	// org/team), and File the definition that lists them, for github.sh.
	Reviewers []string
	File      string
}

// Spec is everything Add needs, as plain values, so the package depends on no
// definition type.
type Spec struct {
	Project    string
	Repository string // owner/name, in GitHub's capitalisation
	// RepositoryID and RepositoryOwnerID are GitHub's numeric ids, which its
	// immutable OIDC subjects carry (repo:<owner>@<owner id>/<name>@<id>:...).
	RepositoryID, RepositoryOwnerID string
	StatePrefix                     string
	Profile                         string // the state profile's name
	Environments                    []Environment
}

// Add writes the bootstrap files for every account the environments name into
// set, under Dir. With no environments it writes nothing.
func Add(set *repofs.FileSet, spec Spec) error {
	if len(spec.Environments) == 0 {
		return nil
	}
	prof, err := check(spec)
	if err != nil {
		return err
	}
	accountText, err := renderAccount(prof)
	if err != nil {
		return err
	}
	accountYAML := []byte(accountText)

	if err := set.Executable(repofs.Managed(path.Join(Dir, "github.sh")), []byte(githubScript(spec))); err != nil {
		return err
	}
	for _, acct := range byAccount(spec.Environments) {
		file := func(name string) repofs.Path { return repofs.Managed(path.Join(Dir, acct.id, name)) }
		if err := set.Bytes(file("account.yaml"), accountYAML); err != nil {
			return err
		}
		if err := set.Bytes(file("roles.yaml"), bytes.ReplaceAll(rolesTemplate, []byte(templateHashPlaceholder), []byte(RolesTemplateSHA256()))); err != nil {
			return err
		}
		for _, r := range acct.regions {
			// Two files, not one with an override: the CLI reads a parameters
			// file only when it is the sole value of --parameter-overrides, and
			// whether this stack creates the OIDC provider is for the script
			// to decide when it runs.
			for _, create := range []bool{false, true} {
				name := "parameters/account-" + r.name
				if create {
					name += "-oidc"
				}
				if err := set.JSON(file(name+".json"), accountParameters(spec, create)); err != nil {
					return err
				}
			}
			for _, e := range r.envs {
				if err := set.JSON(file("parameters/roles-"+e.Name+".json"), rolesParameters(spec, e)); err != nil {
					return err
				}
			}
		}
		if err := set.Executable(file("bootstrap.sh"), []byte(script(spec, prof, acct))); err != nil {
			return err
		}
		if err := set.Bytes(file("README.md"), []byte(readme(spec, prof, acct))); err != nil {
			return err
		}
	}
	return nil
}

// renderAccount is account.yaml for a profile. Its text is what a profile
// version promises, so a test pins a hash of it.
func renderAccount(prof profile) (string, error) {
	tmpl, err := template.New("account").Parse(accountTemplate)
	if err != nil {
		return "", fmt.Errorf("bootstrap: account template: %w", err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, prof); err != nil {
		return "", fmt.Errorf("bootstrap: account template: %w", err)
	}
	return out.String(), nil
}

// check reports why spec cannot be rendered, and returns the profile it asks
// for. These are all things rdk checks earlier (apply reports a missing
// repository as a diagnostic); here they stop a template that would trust
// nobody, or everybody, from being written.
func check(spec Spec) (profile, error) {
	switch {
	case spec.Project == "":
		return profile{}, errors.New("bootstrap: no project name")
	case spec.Repository == "":
		return profile{}, errors.New("bootstrap: no repository, so the roles' trust policies cannot name one")
	case spec.RepositoryID == "" || spec.RepositoryOwnerID == "":
		return profile{}, errors.New("bootstrap: no repository id or owner id, so the roles' trust policies cannot name GitHub's immutable subject")
	case spec.StatePrefix == "":
		return profile{}, errors.New("bootstrap: no state prefix")
	}
	prof, ok := latest(spec.Profile)
	if !ok {
		return profile{}, fmt.Errorf("bootstrap: unknown state profile %q", spec.Profile)
	}
	for _, e := range spec.Environments {
		if e.PlanRole == "" || e.ApplyRole == "" || e.Stack == "" {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no role or stack name", e.Name)
		}
	}
	return prof, nil
}

// parameter is one entry of a CloudFormation parameters file in the form
// `aws cloudformation deploy --parameter-overrides file://` accepts. Only
// these two keys are allowed there; the struct cannot carry another.
type parameter struct {
	ParameterKey   string
	ParameterValue string
}

// accountParameters is the account stack's parameters, for the file with the
// OIDC provider (create) or without. The README's tables are built from this
// and rolesParameters too, so a file and its description cannot disagree.
func accountParameters(spec Spec, create bool) []parameter {
	return []parameter{{"CreateOIDCProvider", fmt.Sprint(create)}, {"StatePrefix", spec.StatePrefix}}
}

func rolesParameters(spec Spec, e Environment) []parameter {
	owner, name, _ := strings.Cut(spec.Repository, "/")
	// Sorted by key, so the file does not depend on how it was assembled.
	return []parameter{
		{"ApplyRoleName", e.ApplyRole},
		{"Environment", e.Name},
		{"PlanRoleName", e.PlanRole},
		{"Project", spec.Project},
		{"RepositoryId", spec.RepositoryID},
		{"RepositoryName", name},
		{"RepositoryOwner", owner},
		{"RepositoryOwnerId", spec.RepositoryOwnerID},
		{"StateBucket", StateBucketName(spec.StatePrefix, e.Account, e.Region)},
	}
}

// AccountParametersMap is accountParameters as a map from parameter key to
// value, for the deployment's JSON file.
func AccountParametersMap(spec Spec, create bool) map[string]string {
	return parametersMap(accountParameters(spec, create))
}

// RolesParametersMap is rolesParameters as a map from parameter key to value,
// for the deployment's JSON file.
func RolesParametersMap(spec Spec, e Environment) map[string]string {
	return parametersMap(rolesParameters(spec, e))
}

func parametersMap(ps []parameter) map[string]string {
	m := make(map[string]string, len(ps))
	for _, p := range ps {
		m[p.ParameterKey] = p.ParameterValue
	}
	return m
}

// account is one AWS account's environments, grouped by region.
type account struct {
	id      string
	regions []region
}

type region struct {
	name string
	envs []Environment
}

// byAccount groups the environments by account and region, each sorted, so
// nothing downstream depends on the order they were given in.
func byAccount(envs []Environment) []account {
	envs = slices.Clone(envs)
	slices.SortFunc(envs, func(a, b Environment) int {
		return cmp.Or(strings.Compare(a.Account, b.Account), strings.Compare(a.Region, b.Region), strings.Compare(a.Name, b.Name))
	})
	var out []account
	for _, e := range envs {
		if len(out) == 0 || out[len(out)-1].id != e.Account {
			out = append(out, account{id: e.Account})
		}
		a := &out[len(out)-1]
		if len(a.regions) == 0 || a.regions[len(a.regions)-1].name != e.Region {
			a.regions = append(a.regions, region{name: e.Region})
		}
		r := &a.regions[len(a.regions)-1]
		r.envs = append(r.envs, e)
	}
	return out
}
