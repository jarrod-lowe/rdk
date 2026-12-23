// Package pipeline renders the deployment pipeline: a workflow in
// .github/workflows that is the same in every repository, and everything it
// runs, which lives in rdk-managed/pipeline/ (DD-8). The workflow is a static
// skeleton (GitHub does not run a symlinked workflow, and reusable workflows
// must also live in .github/workflows), so what varies between repositories is
// the generated environments.json, read by the actions and scripts at run time.
// Like bootstrap, the package does no I/O: it adds files to a repofs.FileSet.
package pipeline

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// TerraformVersion is the Terraform release the pipeline installs. The S3
// backend's use_lockfile needs 1.10 or later, which the generated root also
// requires (required_version). It is an exact version so every run uses the
// one that was tested; raise it deliberately, with the rdk release that does.
const TerraformVersion = "1.17.3"

// WorkflowPath is the workflow, an rdk-owned file outside rdk-managed/
// (DD-14), where GitHub looks for it.
const WorkflowPath = ".github/workflows/rdk.yml"

// Dir is where the pipeline's files go, relative to the managed directory.
const Dir = "pipeline"

//go:embed static/workflow.yml
var workflow []byte

//go:embed all:static/actions static/scripts
var static embed.FS

// terraformPlaceholder stands for TerraformVersion in the action templates.
// A plain replacement, not text/template, which would fight the ${{ }} of
// GitHub's expressions.
const terraformPlaceholder = "@TERRAFORM_VERSION@"

// Environment is one environment as the pipeline needs it.
type Environment struct {
	Name, Type, Account, Region string
	PlanRole, ApplyRole         string // role names, from the names table
	StateBucket, StateKey       string
	// Stack is the environment's roles stack, and RolesTemplateSHA256 the
	// hash of the roles template this rdk generates (the bootstrap check
	// compares it with the one the deployed stack reports).
	Stack, RolesTemplateSHA256 string
	// Reviewers is who must approve a production deployment, from the
	// definition. The pipeline only needs to know whether there is anyone.
	Reviewers []string
}

// Spec is everything Add needs, as plain values.
type Spec struct {
	Project      string
	Repository   string // owner/name, as the roles' trust policies have it
	RepositoryID string // GitHub's numeric id of it, which a roles stack records to show whose it is
	Profile      string // the state profile's tag value, name@version
	Environments []Environment
}

// Add writes the pipeline into set: the workflow (outside the managed dir) and
// the files under Dir. With no environments it writes nothing, so a previously
// written workflow is removed as stale.
func Add(set *repofs.FileSet, spec Spec) error {
	if len(spec.Environments) == 0 {
		return nil
	}
	if err := set.Bytes(repofs.AtRepoRoot(WorkflowPath), workflow); err != nil {
		return err
	}
	doc, err := environmentsDoc(spec)
	if err != nil {
		return err
	}
	if err := set.JSON(repofs.Managed(path.Join(Dir, "environments.json")), doc); err != nil {
		return err
	}
	return fs.WalkDir(static, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, "static/")
		if rel == "workflow.yml" {
			return nil
		}
		content, err := static.ReadFile(p)
		if err != nil {
			return err
		}
		target := repofs.Managed(path.Join(Dir, strings.TrimPrefix(rel, "scripts/")))
		switch {
		case strings.HasPrefix(rel, "actions/"):
			content = []byte(strings.ReplaceAll(string(content), terraformPlaceholder, TerraformVersion))
			return set.Bytes(target, content)
		case path.Base(rel) == "lib.sh": // sourced, not run
			return set.Bytes(target, content)
		default:
			return set.Executable(target, content)
		}
	})
}

// document is environments.json.
type document struct {
	Project      string            `json:"project"`
	Repository   string            `json:"repository"`
	RepositoryID string            `json:"repository_id"`
	StateProfile string            `json:"state_profile"`
	Environments []environmentJSON `json:"environments"`
	All          []string          `json:"all"`
	FirstWave    []string          `json:"first_wave"`
	Production   []string          `json:"production"`
}

type environmentJSON struct {
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Account      string   `json:"account"`
	Region       string   `json:"region"`
	PlanRoleARN  string   `json:"plan_role_arn"`
	ApplyRoleARN string   `json:"apply_role_arn"`
	StateBucket  string   `json:"state_bucket"`
	StateKey     string   `json:"state_key"`
	Reviewers    []string `json:"reviewers"`
	// Stack and RolesTemplateSHA256 are what the bootstrap check compares the
	// deployed roles stack with.
	Stack               string `json:"stack"`
	RolesTemplateSHA256 string `json:"roles_template_sha256"`
}

// environmentsDoc builds environments.json, sorted by name so it does not
// depend on definition order (DD-1). The lists are never null: the workflow
// feeds them to fromJSON.
func environmentsDoc(spec Spec) (document, error) {
	envs := slices.Clone(spec.Environments)
	slices.SortFunc(envs, func(a, b Environment) int { return strings.Compare(a.Name, b.Name) })
	doc := document{Project: spec.Project, Repository: spec.Repository, RepositoryID: spec.RepositoryID, StateProfile: spec.Profile, Environments: []environmentJSON{}, All: []string{}, FirstWave: []string{}, Production: []string{}}
	for _, e := range envs {
		switch e.Type {
		case "development", "stage":
			doc.FirstWave = append(doc.FirstWave, e.Name)
		case "production":
			doc.Production = append(doc.Production, e.Name)
		default:
			return document{}, fmt.Errorf("pipeline: environment %q has type %q, which is not development, stage or production", e.Name, e.Type)
		}
		doc.All = append(doc.All, e.Name)
		reviewers := slices.Clone(e.Reviewers)
		slices.Sort(reviewers)
		if reviewers == nil {
			reviewers = []string{}
		}
		doc.Environments = append(doc.Environments, environmentJSON{
			Name: e.Name, Type: e.Type, Account: e.Account, Region: e.Region,
			PlanRoleARN:  RoleARN(e.Region, e.Account, e.PlanRole),
			ApplyRoleARN: RoleARN(e.Region, e.Account, e.ApplyRole),
			StateBucket:  e.StateBucket, StateKey: e.StateKey, Reviewers: reviewers,
			Stack: e.Stack, RolesTemplateSHA256: e.RolesTemplateSHA256,
		})
	}
	return doc, nil
}

// RoleARN is the ARN of a role in the account, in the partition the region is
// in, as the roles stack builds it (${AWS::Partition}).
func RoleARN(region, account, name string) string {
	partition := "aws"
	switch {
	case strings.HasPrefix(region, "us-gov-"):
		partition = "aws-us-gov"
	case strings.HasPrefix(region, "cn-"):
		partition = "aws-cn"
	}
	return fmt.Sprintf("arn:%s:iam::%s:role/%s", partition, account, name)
}
