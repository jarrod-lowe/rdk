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
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

//go:embed static/roles.yaml
var commentedRoles []byte

// rolesTemplate is what a repository's roles.yaml is made from: ours without its comments,
// which are a third of it. The first line
// says where they are.
var rolesTemplate = append([]byte("# Made by rdk. What each part is for is in the comments of rdk's own copy:\n"+
	"# https://github.com/jarrod-lowe/rdk/blob/main/internal/bootstrap/static/roles.yaml\n"),
	withoutComments(commentedRoles)...)

// withoutComments removes the lines that are only a comment. The YAML lexer says which they
// are, so a # in a text stays. A comment after a value stays too: a test refuses one.
func withoutComments(source []byte) []byte {
	drop := map[int]bool{}
	lines := strings.SplitAfter(string(source), "\n")
	for _, t := range lexer.Tokenize(string(source)) {
		if n := t.Position.Line; t.Type == token.CommentType && strings.HasPrefix(strings.TrimSpace(lines[n-1]), "#") {
			drop[n] = true
		}
	}
	var out strings.Builder
	for i, line := range lines {
		if !drop[i+1] {
			out.WriteString(line)
		}
	}
	return []byte(out.String())
}

// indentLess is the same YAML with the least indentation: a space for each level, and none for
// a list below its key. That was needed while the limit was 51,200 bytes (DD-68), and undoing it would
// only change every project's template. It takes what rdk writes, where a
// text of several lines is not one whose own spaces matter, and tabs are nowhere.
func indentLess(source []byte) []byte {
	type level struct{ was, is int }
	levels := []level{{}}
	var out, comments []string
	for _, line := range strings.SplitAfter(string(source), "\n") {
		text := strings.TrimLeft(line, " ")
		if strings.HasPrefix(text, "#") || strings.TrimSpace(text) == "" {
			comments = append(comments, text)
			continue
		}
		was, item := len(line)-len(text), strings.HasPrefix(text, "- ")
		for levels[len(levels)-1].was > was {
			levels = levels[:len(levels)-1]
		}
		if top := levels[len(levels)-1]; top.was < was {
			if !item {
				top.is++
			}
			levels = append(levels, level{was, top.is})
		}
		is := levels[len(levels)-1].is
		if item {
			levels = append(levels, level{was + len("- "), is + len("- ")})
		}
		// A comment is as far in as what it is about, which follows.
		for _, l := range append(comments, text) {
			if strings.TrimSpace(l) != "" {
				l = strings.Repeat(" ", is) + l
			}
			out = append(out, l)
		}
		comments = nil
	}
	return []byte(strings.Join(append(out, comments...), ""))
}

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

// RolesVersion is the version of the roles template: its RolesVersion output,
// and 1 for a stack that has none. Raise it, here and in roles.yaml, only when
// roles deployed from the older template cannot deploy the Terraform this rdk
// generates, or must no longer be used: the pipeline then refuses to apply until
// the account's administrator has deployed the new roles. For any other change
// the hash alone moves, and the pipeline only warns. Version 1's apply role was
// an administrator, which is why 2 replaced it. Version 2 has no permissions
// boundary, which this Terraform gives every role it creates, and its apply role
// could create a role with any permissions. Refusing both roles the messages in
// queues (DD-24) did not raise it: the older roles deploy the same Terraform, and
// a project already deployed keeps deploying, with a warning. Nor did DeployPolicy, which
// took part of the apply role's inline policies and allows what they did, nor SettingsPolicy and
// ServicesPolicy, in which there are only statements that the roles had before (DD-81). Version 3's roles
// could read what is stored in the whole account (DD-34). Version 4's boundary refuses a
// function its limited credentials (DD-37). Version 5's roles know nothing of Bedrock: they
// can neither make an ai-model's profile nor let a function use one (DD-41). Version 6's can
// neither make a table nor let a function use one (DD-40). Version 7's can neither make an
// HTTP API nor let a function call one (DD-39). Version 8's cannot make a user pool (DD-42).
// Version 9's can neither publish an address nor read one (DD-43). Version 10's can neither
// make a queue nor let a function use one (DD-44). Version 11's cannot make a call that takes a
// login token (DD-46). Version 12's can neither make an alarm nor read one (DD-47). Versions
// 13's and 14's can neither replace the first secret of a test login nor let the tests of a
// deployment make one (DD-49). Version 15's cannot make the open route for an API's document
// (DD-48). Version 16's can neither make a CDN nor read one (DD-54). Nor did the topics for
// alarms that each environment names raise it (DD-58): roles from before cannot read such a
// topic, which only the pipeline's check of its subscribers does, and that then says so.
// Version 17's can neither make live updates nor read them, and its boundary refuses a function
// that sends one (DD-60). Version 23's can neither make a dashboard nor read one (DD-62). Those of
// versions before 26 do not let the tests in a browser log in with another project's test login (DD-63). Version
// 26's know nothing of domain names: no certificate, no record and no role that reaches a zone
// elsewhere (DD-55). Version 29's can neither make a secret nor let a function read one (DD-61).
// Version 30's boundary refuses rdk's own function the numbers of CDNs (DD-65). Version 32's can
// neither make a vector bucket nor let a function use one (DD-67). Version 33's can neither
// make an event bus nor read one, and its boundary refuses a function that sends events or reads a
// table's stream (DD-64). Version 34's apply role can delete a file that a bucket has locked (DD-74).
// Version 35's cannot give an API a name of its own (DD-69). Version 36's let the proof of one name
// reach those of the names inside it, which can be another environment's now (DD-66). Version 37's
// cannot turn on a table's backups (DD-75). Version 38's can neither make a schedule nor read one, nor
// give EventBridge Scheduler a role (DD-70). Version 39's can neither make a step function nor read one, nor
// give Step Functions a role, and its boundary refuses a function that starts a job or answers a step (DD-80).
// Version 40's can neither make an encryption key nor read one, and its boundary refuses what connects to a store that has one
// (DD-84). Version 41's boundary refuses calls to an API's stage for new code (DD-86). Version 42's can neither put a policy on
// an event bus nor subscribe to one of another project (DD-91). Nothing here has the numbers from 18 to 22, 24, 27, 28 and 31.
const RolesVersion = 43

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
// subdirectory per account name follows: it holds the two templates, the
// script and the README, and no deployment data (an account's number, regions
// and the stacks' parameters are in the deployment's JSON).
const Dir = "bootstrap"

// Environment is one environment and the names the naming policy gave its
// roles and stack.
type Environment struct {
	naming.Environment
	// AccountName is the account's name in the definitions, which names the
	// bootstrap directory.
	AccountName                string
	PlanRole, ApplyRole, Stack string
	// RolePath is the IAM path of every role the modules create here, and
	// Boundary the managed policy that limits each of them (DD-22).
	RolePath, Boundary string
	// ReadPolicy is the managed policy of what both roles may read, and never may (DD-34).
	ReadPolicy string
	// DeployPolicy is the managed policy of what the apply role may do beside its inline
	// policies, which IAM limits together.
	DeployPolicy string
	// WebPolicy is the managed policy of what the apply role may do for websites (DD-54).
	WebPolicy string
	// EventsPolicy is the managed policy of what the apply role may do for events (DD-64).
	EventsPolicy string
	// SettingsPolicy is the managed policy with the rest of what both roles may read, and
	// ServicesPolicy the one of what the apply role may do with single services (DD-81).
	SettingsPolicy, ServicesPolicy string
	// ParameterPath is the path of SSM parameters that is the environment's own. A
	// definition may open what is under it to both roles.
	ParameterPath string
	// PublishedPath is the path of what the projects of the environment publish for each other,
	// which both roles may read, and ProjectPublishedPath this project's part, in which the
	// apply role may write (DD-43).
	PublishedPath, ProjectPublishedPath string
	// Zones is what the dns-zone definitions are here (DD-55), in any order. It is the
	// deployment's, as Account and Region are, so Add does not look at it.
	Zones []Zone
	// AlarmTopic is the ARN of the SNS topic that the environment's alarms go to, which both
	// roles may read the settings of, or empty if there is none (DD-58). The deployment gives it.
	AlarmTopic string
}

// FillNames sets e's names from the naming table, where the naming run put them
// with every other name; a missing one is an error, and an rdk bug.
func (e *Environment) FillNames(names naming.Table) error {
	for _, f := range []struct {
		input string
		dst   *string
	}{{InputPlanRole, &e.PlanRole}, {InputApplyRole, &e.ApplyRole}, {InputStack, &e.Stack}, {InputRolePath, &e.RolePath}, {InputBoundary, &e.Boundary}, {InputRead, &e.ReadPolicy}, {InputDeploy, &e.DeployPolicy}, {InputWeb, &e.WebPolicy}, {InputEvents, &e.EventsPolicy}, {InputSettings, &e.SettingsPolicy}, {InputServices, &e.ServicesPolicy}, {InputParameterPath, &e.ParameterPath},
		{InputPublishedPath, &e.PublishedPath}, {InputProjectPublishedPath, &e.ProjectPublishedPath}} {
		name, ok := names.Get(e.Name, Resource, f.input)
		if !ok {
			return fmt.Errorf("no %s name for rdk in environment %q", f.input, e.Name)
		}
		*f.dst = name
	}
	return nil
}

// Spec is everything Add needs, as plain values, so the package depends on no
// definition type. Add writes files that are the same for every deployment
// (they hold no data of one), so it needs only the project, the profile and the
// environments with their account names and the names the policy gave them.
// The deployment's own values (Repository to StatePrefix, and each
// environment's Account and Region) feed the stack parameters that go into the
// deployment's JSON, through RolesParametersMap and AccountParametersMap;
// CheckDeployment says whether they are fit to.
type Spec struct {
	Project    string
	Repository string // owner/name, in GitHub's capitalisation
	// RepositoryID and RepositoryOwnerID are GitHub's numeric ids, which its
	// immutable OIDC subjects carry (repo:<owner>@<owner id>/<name>@<id>:...).
	RepositoryID, RepositoryOwnerID string
	StatePrefix                     string
	Profile                         string // the state profile's name
	Environments                    []Environment
	// Permissions is what the definitions ask the apply role to be allowed, and the
	// boundary of the roles that it makes.
	Permissions perm.Policy
	// DNSZones is whether the project has a dns-zone. Then dns-roles.sh and its template are
	// written, for a deployment file that reaches a zone by role.
	DNSZones bool
	// NameKinds is the kind of the definition that asks each zone for each name, by the zone's
	// definition and the name as asked for: what a name needs beside its records differs.
	NameKinds map[string]map[string]string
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
	rolesYAML, err := RolesTemplate(spec.Permissions)
	if err != nil {
		return err
	}
	permissions, err := addPermissions(set, spec.Permissions)
	if err != nil {
		return err
	}

	if err := set.Executable(repofs.Managed(path.Join(Dir, "github.sh")), []byte(githubScript(spec))); err != nil {
		return err
	}
	if err := set.Executable(repofs.Managed(path.Join(Dir, "protect.sh")), protectScript); err != nil {
		return err
	}
	if err := set.Executable(repofs.Managed(path.Join(Dir, "security.sh")), securityScript); err != nil {
		return err
	}
	if spec.DNSZones {
		if err := set.Bytes(repofs.Managed(path.Join(Dir, "dns-roles.yaml")), dnsRolesTemplate); err != nil {
			return err
		}
		if err := set.Executable(repofs.Managed(path.Join(Dir, "dns-roles.sh")), []byte(dnsRolesScript())); err != nil {
			return err
		}
	}
	for _, acct := range byAccount(spec.Environments) {
		file := func(name string) repofs.Path { return repofs.Managed(path.Join(Dir, acct.name, name)) }
		if err := set.Bytes(file("account.yaml"), accountYAML); err != nil {
			return err
		}
		if err := set.Bytes(file("roles.yaml"), rolesYAML); err != nil {
			return err
		}
		if err := set.Executable(file("bootstrap.sh"), []byte(script(spec, acct))); err != nil {
			return err
		}
		if err := set.Bytes(file("README.md"), []byte(readme(spec, prof, acct, permissions))); err != nil {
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

// CheckDeployment reports why the deployment's values in spec cannot make the
// stacks' parameters: these are all things rdk checks earlier (the deployment
// file's schema requires the ids, and its path gives the repository), and here
// they stop a roles stack that would trust nobody, or everybody, from being
// described.
func CheckDeployment(spec Spec) error {
	switch {
	case spec.Repository == "":
		return errors.New("bootstrap: no repository, so the roles' trust policies cannot name one")
	case spec.RepositoryID == "" || spec.RepositoryOwnerID == "":
		return errors.New("bootstrap: no repository id or owner id, so the roles' trust policies cannot name GitHub's immutable subject")
	case spec.StatePrefix == "":
		return errors.New("bootstrap: no state prefix")
	}
	return nil
}

// check reports why spec cannot be rendered, and returns the profile it asks
// for. These are all things rdk checks earlier; here they stop a template that
// would be written for nobody from being written.
func check(spec Spec) (profile, error) {
	if spec.Project == "" {
		return profile{}, errors.New("bootstrap: no project name")
	}
	prof, ok := latest(spec.Profile)
	if !ok {
		return profile{}, fmt.Errorf("bootstrap: unknown state profile %q", spec.Profile)
	}
	for _, e := range spec.Environments {
		if !accountNamePattern.MatchString(e.AccountName) {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no account name that can name a directory", e.Name)
		}
		if e.PlanRole == "" || e.ApplyRole == "" || e.Stack == "" {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no role or stack name", e.Name)
		}
		if err := naming.CheckRolePath(e.RolePath); err != nil {
			return profile{}, fmt.Errorf("bootstrap: environment %q: %w", e.Name, err)
		}
		if err := naming.CheckParameterPath(e.ParameterPath); err != nil {
			return profile{}, fmt.Errorf("bootstrap: environment %q: the parameters' path: %w", e.Name, err)
		}
		for _, p := range []string{e.PublishedPath, e.ProjectPublishedPath} {
			if err := naming.CheckPublishedPath(p); err != nil {
				return profile{}, fmt.Errorf("bootstrap: environment %q: the path of published addresses: %w", e.Name, err)
			}
		}
		if len(spec.Permissions.Grants) > 0 && len(e.Stack) > perm.MaxStackName {
			return profile{}, fmt.Errorf("bootstrap: environment %q has a stack name of %d characters, and with permissions it may have %d: CloudFormation would cut the policy's name, which the apply role is kept from changing by", e.Name, len(e.Stack), perm.MaxStackName)
		}
		if e.Boundary == "" {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no permissions boundary name", e.Name)
		}
		if e.ReadPolicy == "" {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no read policy name", e.Name)
		}
		if e.DeployPolicy == "" {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no deploy policy name", e.Name)
		}
		if e.WebPolicy == "" {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no web policy name", e.Name)
		}
		if e.EventsPolicy == "" {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no events policy name", e.Name)
		}
		if e.SettingsPolicy == "" {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no settings policy name", e.Name)
		}
		if e.ServicesPolicy == "" {
			return profile{}, fmt.Errorf("bootstrap: environment %q has no services policy name", e.Name)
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
	params := []parameter{
		{"AlarmTopic", e.AlarmTopic},
		{"ApplyRoleName", e.ApplyRole},
		{"BoundaryPolicyName", e.Boundary},
		{"DeployPolicyName", e.DeployPolicy},
		{"Environment", e.Name},
		{"EventsPolicyName", e.EventsPolicy},
		{"ParameterPath", e.ParameterPath},
		{"PlanRoleName", e.PlanRole},
		{"Project", spec.Project},
		{"ProjectPublishedPath", e.ProjectPublishedPath},
		{"PublishedPath", e.PublishedPath},
		{"ReadPolicyName", e.ReadPolicy},
		{"RepositoryId", spec.RepositoryID},
		{"RepositoryName", name},
		{"RepositoryOwner", owner},
		{"RepositoryOwnerId", spec.RepositoryOwnerID},
		{"RolePath", e.RolePath},
		{"ServicesPolicyName", e.ServicesPolicy},
		{"SettingsPolicyName", e.SettingsPolicy},
		{"StateBucket", StateBucketName(spec.StatePrefix, e.Account, e.Region)},
		{"WebPolicyName", e.WebPolicy},
	}
	params = append(params, zoneParameters(e)...)
	slices.SortFunc(params, func(a, b parameter) int { return strings.Compare(a.ParameterKey, b.ParameterKey) })
	return params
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

// accountNamePattern is what an account name must look like to name a
// directory and be a word in the script: rdk's resource-name rule (the
// environment's account field is an identifier). The generated scripts' own
// checks of the names they read are the same shape or wider, which cannot let
// through a name this refuses to write.
var accountNamePattern = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)

// account is the environments of one account name.
type account struct {
	name string
	envs []Environment // sorted by name
}

// byAccount groups the environments by account name, each group and the list
// sorted, so nothing downstream depends on the order they were given in.
func byAccount(envs []Environment) []account {
	envs = slices.Clone(envs)
	slices.SortFunc(envs, func(a, b Environment) int {
		return cmp.Or(strings.Compare(a.AccountName, b.AccountName), strings.Compare(a.Name, b.Name))
	})
	var out []account
	for _, e := range envs {
		if len(out) == 0 || out[len(out)-1].name != e.AccountName {
			out = append(out, account{name: e.AccountName})
		}
		a := &out[len(out)-1]
		a.envs = append(a.envs, e)
	}
	return out
}
