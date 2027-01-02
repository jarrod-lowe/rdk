// Package pipeline renders the deployment pipeline: a workflow in
// .github/workflows that is the same in every repository, and everything it
// runs, which lives in rdk-managed/pipeline/ (DD-8). The workflow is a static
// skeleton (GitHub does not run a symlinked workflow, and reusable workflows
// must also live in .github/workflows), so what varies between repositories is
// the generated environments.json and checks.json (definitions) and the deployment's
// JSON (its data), read by the actions and scripts at run time. One job of the weekly
// workflow, with its action and script, is only for a project that takes shared policies or schemas.
// Like bootstrap, the package does no I/O: it adds files to a repofs.FileSet.
package pipeline

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// TerraformVersion is the Terraform release the pipeline installs. The S3
// backend's use_lockfile needs 1.10 or later, which the generated root also
// requires (required_version). It is an exact version so every run uses the
// one that was tested. scripts/update-versions.sh raises it, and TerraformSHA256 with it.
const TerraformVersion = "1.17.3"

// TerraformSHA256 is the hash of that release's archive for the workflow's runner,
// terraform_<version>_linux_amd64.zip. install-terraform.sh runs nothing from an
// archive with another one. It is in a list that HashiCorp signs, which
// scripts/update-versions.sh checks. rdk's own CI installs Terraform with the script and
// this hash, so a wrong one fails there.
const TerraformSHA256 = "c020da3e2b9e6ab1484119034bfe4233aa2b1669fc10e2455edded020ccd0510"

// WorkflowPath is the workflow, an rdk-owned file outside rdk-managed/
// (DD-14), where GitHub looks for it.
const WorkflowPath = ".github/workflows/rdk.yml"

// SecurityWorkflowPath is the workflow that asks every week for known vulnerabilities, for
// a new release of rdk and for new versions of shared policies, another rdk-owned file outside rdk-managed/.
const SecurityWorkflowPath = ".github/workflows/rdk-security.yml"

// Dir is where the pipeline's files go, relative to the managed directory.
const Dir = "pipeline"

//go:embed static/workflow.yml
var workflow []byte

//go:embed static/security.yml
var securityWorkflow []byte

//go:embed all:static/actions static/scripts
var static embed.FS

// terraformPlaceholders fills in TerraformVersion and its hash in the action
// templates. A plain replacement, not text/template, which would fight the ${{ }}
// of GitHub's expressions.
var terraformPlaceholders = strings.NewReplacer("@TERRAFORM_VERSION@", TerraformVersion, "@TERRAFORM_SHA256@", TerraformSHA256)

// Environment is one environment's definition as the pipeline needs it. Where
// it runs (account, region, role ARNs, state bucket, reviewers) is data of a
// deployment, which the pipeline reads at run time from the JSON file for the
// repository it runs in (DD-15); nothing of it is here.
type Environment struct {
	Name, Type  string
	AccountName string // the definition's account name, not a number
	StateKey    string
	// Stack is the environment's roles stack, and RolesTemplateSHA256 the
	// hash of the roles template this rdk generates (the bootstrap check
	// compares it with the one the deployed stack reports).
	Stack, RolesTemplateSHA256 string
	// RolesBaseSHA256 is the hash of the same template without this repository's
	// permissions, and empty if it has none, as it is then the other one.
	RolesBaseSHA256 string
	// RolesVersion is the version of that template: an apply refuses
	// to use a deployed stack with a lower one.
	RolesVersion int
	// PlanRole and ApplyRole are the names the naming policy gave the roles,
	// which the scripts hold the deployment's ARNs and parameters to.
	PlanRole, ApplyRole string
	// RolePath is the IAM path of the roles the generated Terraform creates, and
	// Boundary their permissions boundary. The scripts hold the deployment's
	// parameters to them, and the bootstrap check the deployed stack's.
	RolePath, Boundary string
	// ParameterPath is the path of the environment's own SSM parameters, which the
	// modules are given. The scripts hold both to it too.
	ParameterPath string
	// PublishedPath and ProjectPublishedPath are the paths of the addresses that projects publish
	// for each other, and of those that this one does. The roles stack was deployed with them too.
	PublishedPath, ProjectPublishedPath string
	// VersionsKept is how many versions of each function versions.sh leaves, and 0 without any function.
	VersionsKept int
	// Rollout is how new code of the functions gets its share of the calls, for canary.sh. It is nil without any function.
	Rollout *Rollout
	// Audit is where its audit reports go, or nil if nowhere (DD-88).
	Audit *Audit
	// MissingReviewers and DifferentReviewers are what a pull request does, warn or fail, when GitHub has
	// nobody, or others, to approve a production environment (DD-87). They are empty for any other.
	MissingReviewers, DifferentReviewers string
}

// Rollout is one rollout of a policy/rollout, or of rdk's own (DD-86).
type Rollout struct {
	Name     string `json:"name"`
	Strategy string `json:"strategy"`
	// Steps and AlarmsAlreadyOn are left out for a strategy that has none.
	Steps           []RolloutStep `json:"steps,omitempty"`
	AlarmsAlreadyOn string        `json:"alarms_already_on,omitempty"`
}

// RolloutStep is one step: the share is in percent, and the wait is after each run of the tests.
type RolloutStep struct {
	Share       int `json:"share"`
	TestRuns    int `json:"test_runs"`
	WaitSeconds int `json:"wait_seconds"`
}

// OpenAPICopy is a document with the schemas that it uses, and where each of its lines is from: see openapi.Lint.
type OpenAPICopy struct{ Document, Places []byte }

// Audit is what a policy/audit says for one environment.
type Audit struct {
	Address string `json:"address"`
	// WaitSeconds is how long audit.sh waits for a decision, and WhenUnanswered what it does without one: stop, or
	// continue.
	WaitSeconds    int    `json:"wait_seconds"`
	WhenUnanswered string `json:"when_unanswered"`
}

// Spec is everything Add needs, as plain values.
type Spec struct {
	Project      string
	Environments []Environment
	// Permissions is what the definitions need the deployed roles to allow beyond
	// what every repository's do, sorted by id.
	Permissions []Permission
	// Checks are the standard code checks that the definitions' kinds ask for. Add puts
	// the project's own beside them.
	Checks []codecheck.Name
	// OpenAPI is the OpenAPI documents of the repository's APIs, for the check of that name,
	// by their paths from its root.
	OpenAPI []string
	// OpenAPICopies has a copy of each of them that uses schemas in files of their own, by its path. The check looks at that.
	OpenAPICopies map[string]OpenAPICopy
	// DeployTests is the names of the definitions of tests that run after each deployment,
	// sorted (DD-45).
	DeployTests []string
	// CanaryTests is the names of the definitions of tests that run on new versions of functions, during a
	// rollout, sorted (DD-86).
	CanaryTests []string
	// TypeScript is the apps of the typescript definitions, sorted by name (DD-52).
	TypeScript []codecheck.TypeScriptApp
	// Fetched is the names of the definitions that want a copy of a file from somewhere else,
	// sorted: the check of a pull request looks whether these have changed (DD-48).
	Fetched []string
	// PolicySources is the repositories that policies and schemas come from, sorted by name (DD-79, DD-89):
	// policy-versions.sh asks for newer versions of those. Without any, neither the script nor its
	// job is there.
	PolicySources []PolicySource
	// TestLoginPools is the names of the definitions of user pools that have test logins, sorted
	// (DD-49): replace-secrets.sh looks in those.
	TestLoginPools []string
	// Functions is the names of the definitions of functions, sorted (DD-83): versions.sh looks after
	// their versions.
	Functions []string
	// Secrets is the names of the definitions of secrets, sorted (DD-61): secret.sh and
	// check-secrets.sh look at those.
	Secrets []string
	// PublishedApps is the apps that are published to a bucket, sorted by name (DD-59):
	// publish.sh does that.
	PublishedApps []schema.PublishedApp
	// BrowserTests is the definitions of tests in a browser that run after each deployment, sorted
	// by name (DD-63).
	BrowserTests []schema.BrowserTests
}

// PolicySource is one definition of policies, or of schemas, from another repository.
type PolicySource struct {
	Name string `json:"name"`
	// File is the definition's file, from the root of the repository.
	File string `json:"file"`
	// Repository is the owner and the name, on github.com.
	Repository string `json:"repository"`
	Version    string `json:"version"`
	// What is "schemas" for those, and left out for policies.
	What string `json:"what,omitempty"`
}

// sharedPoliciesMark is the line of security.yml that the job for shared policies follows, at the
// end of the file. The job is there, and not in a file of its own, so that Dependabot and the
// linters see it.
const sharedPoliciesMark = "\n  # @SHARED_POLICIES@\n"

// ofSharedPolicies reports whether a static file, by its path, is only for a project that takes
// policies or schemas from other repositories.
func ofSharedPolicies(p string) bool {
	return p == "static/scripts/policy-versions.sh" || strings.HasPrefix(p, "static/actions/policy-versions/")
}

// ofAudit reports whether a static file, by its path, is only for a project whose audit reports go somewhere.
func ofAudit(p string) bool {
	return p == "static/scripts/audit.sh" || p == "static/scripts/audit-report.sh"
}

// auditSteps are the steps of an action that are only for such a project, between two marks.
var auditSteps = regexp.MustCompile(`(?s)    # @AUDIT@\n(.*?)    # @END_AUDIT@\n`)

// actionFile is a composite action, with the steps for the audit report if there are to be any.
func actionFile(content []byte, audit bool) []byte {
	steps := ""
	if audit {
		steps = "$1"
	}
	return []byte(terraformPlaceholders.Replace(auditSteps.ReplaceAllString(string(content), steps)))
}

// securityFile is rdk-security.yml, with the job for shared policies if there are any.
func securityFile(sharedPolicies bool) ([]byte, error) {
	every, job, found := strings.Cut(string(securityWorkflow), sharedPoliciesMark)
	const only, two = "The only job here that can write", "One of the two jobs here that can write"
	if !found || !strings.Contains(every, only) {
		return nil, errors.New("pipeline: security.yml has no mark for the job for shared policies, or no comment to change")
	}
	if !sharedPolicies {
		return []byte(every), nil
	}
	return []byte(strings.Replace(every, only, two, 1) + "\n" + job), nil
}

// DeployTestsOutput is the output of the root module that deploy-tests.sh gets what it needs
// from. No output of a module of the user's has this name: those are <definition>_<output>, a
// definition's name has no _, and rdk is not a name for one.
const DeployTestsOutput = "rdk_deploy_tests"

// BrowserTestsOutput is the same for browser-tests.sh.
const BrowserTestsOutput = "rdk_browser_tests"

// Permission is one statement that the deployed roles must have, by its id in the
// roles stack's outputs, and the definitions that ask for it.
type Permission struct {
	ID          string   `json:"id"`
	Definitions []string `json:"definitions"`
}

// ImplementedChecks lists the code checks that have a script, sorted.
func ImplementedChecks() []codecheck.Name {
	scripts, err := fs.Glob(static, "static/scripts/checks/*.sh")
	if err != nil {
		panic(err) // unreachable: the pattern is a constant
	}
	var names []codecheck.Name
	for _, p := range scripts {
		names = append(names, codecheck.Name(strings.TrimSuffix(path.Base(p), ".sh")))
	}
	return codecheck.Union(names)
}

// checksDocument is checks.json: the code checks that suit this repository. It is a file
// of its own, and not part of environments.json, because code-checks.sh also reads it on
// a laptop, and it has nothing to do with where anything is deployed. The scripts add the
// checks for what git tracks (read_checks in lib.sh), which rdk apply does not know.
type checksDocument struct {
	Checks []codecheck.Name `json:"checks"`
	// OpenAPI is left out when there are none, so that nothing changes for a repository
	// without an API.
	OpenAPI []string `json:"openapi,omitempty"`
	// TypeScript is left out in the same way.
	TypeScript []codecheck.TypeScriptApp `json:"typescript,omitempty"`
	// BrowserTests is the names of the definitions, whose code the checks of TypeScript look at. It
	// is left out in the same way.
	BrowserTests []string `json:"browser_tests,omitempty"`
}

// Add writes the pipeline into set: the workflows (outside the managed dir) and
// the files under Dir. With no environments it writes nothing, so a previously
// written workflow is removed as stale.
func Add(set *repofs.FileSet, spec Spec) error {
	if len(spec.Environments) == 0 {
		return nil
	}
	if err := set.Bytes(repofs.AtRepoRoot(WorkflowPath), workflow); err != nil {
		return err
	}
	security, err := securityFile(len(spec.PolicySources) > 0)
	if err != nil {
		return err
	}
	if err := set.Bytes(repofs.AtRepoRoot(SecurityWorkflowPath), security); err != nil {
		return err
	}
	doc, err := environmentsDoc(spec)
	if err != nil {
		return err
	}
	if err := set.JSON(repofs.Managed(path.Join(Dir, "environments.json")), doc); err != nil {
		return err
	}
	checks := codecheck.Union(spec.Checks, []codecheck.Name{codecheck.Hook})
	for _, n := range checks {
		if !slices.Contains(ImplementedChecks(), n) {
			return fmt.Errorf("pipeline: a kind asks for the code check %q, which has no script", n)
		}
	}
	var browserTests []string
	for _, t := range spec.BrowserTests {
		browserTests = append(browserTests, t.Name)
	}
	if err := set.JSON(repofs.Managed(path.Join(Dir, "checks.json")), checksDocument{Checks: checks, OpenAPI: spec.OpenAPI, TypeScript: spec.TypeScript, BrowserTests: browserTests}); err != nil {
		return err
	}
	for _, file := range slices.Sorted(maps.Keys(spec.OpenAPICopies)) {
		c := spec.OpenAPICopies[file]
		for ending, content := range map[string][]byte{".json": c.Document, ".places": c.Places} {
			if err := set.Bytes(repofs.Managed(path.Join(Dir, "openapi", file+ending)), content); err != nil {
				return err
			}
		}
	}
	audit := slices.ContainsFunc(spec.Environments, func(e Environment) bool { return e.Audit != nil })
	return fs.WalkDir(static, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if ofSharedPolicies(p) && len(spec.PolicySources) == 0 || ofAudit(p) && !audit {
			return nil
		}
		rel := strings.TrimPrefix(p, "static/")
		content, err := static.ReadFile(p)
		if err != nil {
			return err
		}
		target := repofs.Managed(path.Join(Dir, strings.TrimPrefix(rel, "scripts/")))
		switch {
		case strings.HasPrefix(rel, "actions/"):
			return set.Bytes(target, actionFile(content, audit))
		case strings.HasSuffix(rel, ".sh") && !strings.HasSuffix(rel, "lib.sh"):
			return set.Executable(target, content)
		default: // sourced or read, not run
			return set.Bytes(target, content)
		}
	})
}

// document is environments.json: definitions only, so it is the same for every
// deployment of them.
type document struct {
	Project      string            `json:"project"`
	Environments []environmentJSON `json:"environments"`
	All          []string          `json:"all"`
	FirstWave    []string          `json:"first_wave"`
	Production   []string          `json:"production"`
	// Permissions is left out when there are none, so that nothing changes for a
	// repository without any.
	Permissions []Permission `json:"permissions,omitempty"`
	// DeployTests is left out in the same way.
	DeployTests []string `json:"deploy_tests,omitempty"`
	// CanaryTests too.
	CanaryTests []string `json:"canary_tests,omitempty"`
	// Fetched too.
	Fetched []string `json:"fetched,omitempty"`
	// PolicySources too.
	PolicySources []PolicySource `json:"policy_sources,omitempty"`
	// TestLoginPools too.
	TestLoginPools []string `json:"test_login_pools,omitempty"`
	// Functions too.
	Functions []string `json:"functions,omitempty"`
	// Secrets too.
	Secrets []string `json:"secrets,omitempty"`
	// PublishedApps too.
	PublishedApps []schema.PublishedApp `json:"published_apps,omitempty"`
	// BrowserTests too.
	BrowserTests []schema.BrowserTests `json:"browser_tests,omitempty"`
}

type environmentJSON struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	AccountName string `json:"account_name"`
	StateKey    string `json:"state_key"`
	// Stack, RolesTemplateSHA256 and RolesVersion are what the bootstrap check compares the
	// deployed roles stack with.
	Stack               string `json:"stack"`
	RolesTemplateSHA256 string `json:"roles_template_sha256"`
	RolesBaseSHA256     string `json:"roles_base_sha256,omitempty"`
	RolesVersion        int    `json:"roles_version"`
	// PlanRole and ApplyRole are the only roles a job may assume.
	PlanRole  string `json:"plan_role"`
	ApplyRole string `json:"apply_role"`
	// RolePath and RoleBoundary are what the roles stack must have been deployed
	// with for the apply role to be able to create the modules' roles.
	RolePath     string `json:"role_path"`
	RoleBoundary string `json:"role_boundary"`
	// ParameterPath is so for the roles to be able to read the parameters of a module.
	ParameterPath string `json:"parameter_path"`
	// PublishedPath and ProjectPublishedPath are so for the roles to be able to read and to
	// publish addresses (DD-43).
	PublishedPath        string `json:"published_path"`
	ProjectPublishedPath string `json:"project_published_path"`
	// VersionsKept is left out where there is no function.
	VersionsKept int `json:"versions_kept,omitempty"`
	// Rollout too.
	Rollout *Rollout `json:"rollout,omitempty"`
	// Audit is left out where no report goes anywhere.
	Audit *Audit `json:"audit,omitempty"`
	// MissingReviewers and DifferentReviewers are only for production.
	MissingReviewers   string `json:"missing_reviewers,omitempty"`
	DifferentReviewers string `json:"different_reviewers,omitempty"`
}

// environmentsDoc builds environments.json, sorted by name so it does not
// depend on definition order (DD-1). The lists are never null: the workflow
// feeds them to fromJSON.
func environmentsDoc(spec Spec) (document, error) {
	envs := slices.Clone(spec.Environments)
	slices.SortFunc(envs, func(a, b Environment) int { return strings.Compare(a.Name, b.Name) })
	doc := document{Project: spec.Project, Environments: []environmentJSON{}, All: []string{}, FirstWave: []string{}, Production: []string{}, Permissions: spec.Permissions, DeployTests: spec.DeployTests, CanaryTests: spec.CanaryTests, Fetched: spec.Fetched, PolicySources: spec.PolicySources, TestLoginPools: spec.TestLoginPools, Functions: spec.Functions, Secrets: spec.Secrets, PublishedApps: spec.PublishedApps, BrowserTests: spec.BrowserTests}
	for _, e := range envs {
		switch e.Type {
		case naming.TypeDev, naming.TypeStage:
			doc.FirstWave = append(doc.FirstWave, e.Name)
		case naming.TypeProd:
			doc.Production = append(doc.Production, e.Name)
		default:
			return document{}, fmt.Errorf("pipeline: environment %q has type %q, which is not dev, stage or prod", e.Name, e.Type)
		}
		doc.All = append(doc.All, e.Name)
		doc.Environments = append(doc.Environments, environmentJSON{
			Name: e.Name, Type: e.Type, AccountName: e.AccountName, StateKey: e.StateKey,
			Stack: e.Stack, RolesTemplateSHA256: e.RolesTemplateSHA256, RolesBaseSHA256: e.RolesBaseSHA256, RolesVersion: e.RolesVersion,
			PlanRole: e.PlanRole, ApplyRole: e.ApplyRole, RolePath: e.RolePath, RoleBoundary: e.Boundary, ParameterPath: e.ParameterPath,
			PublishedPath: e.PublishedPath, ProjectPublishedPath: e.ProjectPublishedPath, VersionsKept: e.VersionsKept, Rollout: e.Rollout,
			MissingReviewers: e.MissingReviewers, DifferentReviewers: e.DifferentReviewers, Audit: e.Audit,
		})
	}
	return doc, nil
}

// RoleARN is the ARN of a role in the account, in the partition the region is
// in, as the roles stack builds it (${AWS::Partition}).
func RoleARN(region, account, name string) string {
	return fmt.Sprintf("arn:%s:iam::%s:role/%s", Partition(region), account, name)
}

// Partition is the partition that a region is in.
func Partition(region string) string {
	switch {
	case strings.HasPrefix(region, "us-gov-"):
		return "aws-us-gov"
	case strings.HasPrefix(region, "cn-"):
		return "aws-cn"
	}
	return "aws"
}
