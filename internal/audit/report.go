// Package audit makes a full report of a project: what its definitions say and come to, and a list of all that is less
// safe than rdk's own defaults (DD-88). It is for a system that decides what may be deployed, and rdk does not guess
// what that wants to check. So everything that rdk knows is in it, but for secrets and code.
//
// It works out nothing itself that rdk apply does too: the values are those that apply generates from
// (internal/apply, internal/settings, internal/classification). It needs no network, and the same files always make the
// same report.
package audit

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/explain"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// Format is the version of the report's form. It is raised when a receiver has to read something in another way, and not
// when something is added.
const Format = 1

// Report is the whole of it. A file in it is always from the root of the repository.
type Report struct {
	Format int `json:"audit_format"`
	// About and Source are only in a report that the pipeline sends, whose audit.sh fills them in. Nobody knows them on a laptop, and they are then
	// left out.
	About  *About  `json:"report,omitempty"`
	Source *Source `json:"source,omitempty"`

	Deployment   Deployment    `json:"deployment"`
	Definitions  []Definition  `json:"definitions"`
	Connections  []Connection  `json:"connections"`
	Permissions  []Permission  `json:"permissions"`
	Environments []Environment `json:"environments"`
	Documents    []Document    `json:"documents"`
	Checks       []Check       `json:"checks"`
	Bypasses     []Bypass      `json:"bypasses"`
	// Warnings are those of an apply.
	Warnings []Warning `json:"warnings"`
	// NotSeen is what rdk cannot look into, in words.
	NotSeen []string `json:"not_seen"`
}

// About is which report it is, for the receiver to tell it from others.
type About struct {
	ID          string `json:"id"`
	Moment      string `json:"moment"`
	Environment string `json:"environment"`
	Repository  string `json:"repository"`
	Commit      string `json:"commit"`
	Run         string `json:"run"`
	Attempt     int    `json:"attempt"`
}

// Source is where the code is.
type Source struct {
	CloneURL    string       `json:"clone_url"`
	Ref         string       `json:"ref"`
	Commit      string       `json:"commit"`
	CommitURL   string       `json:"commit_url"`
	PullRequest *PullRequest `json:"pull_request"`
}

// PullRequest is the one that the report is about, if it is about one.
type PullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Commit string `json:"commit"` // the last of its own branch
}

// Deployment is what deploys.
type Deployment struct {
	RdkVersion string `json:"rdk_version"`
	// ApprovedBy is who approved the deployment, by their logins. Only the pipeline knows.
	ApprovedBy []string `json:"approved_by,omitempty"`
	// Result is how it went: succeeded, failed or cancelled. Only the report after a deployment has it.
	Result string `json:"result,omitempty"`
}

// Files lists the files of the repository, sorted, for what has to be found in them.
type Files func() ([]string, error)

// builder has what the parts of the report are made from.
type builder struct {
	store   repofs.Store
	project apply.Project
	envs    []naming.Environment
	// byType is true while there are no environments. envs is then one for each type.
	byType  bool
	files   []string
	written map[string]map[string]any // each definition as it is written, by its file
	report  Report
}

// Make reports on the repository. It writes nothing, and refuses what rdk apply by the same version refuses. The
// warnings are those of an apply.
func Make(store repofs.Store, version string, files Files) (Report, []diag.Diagnostic, error) {
	p, err := apply.Examine(store, version)
	if err != nil {
		return Report{}, nil, err
	}
	b := builder{store: store, project: p, written: map[string]map[string]any{}, report: Report{Format: Format, Deployment: Deployment{RdkVersion: version},
		// Each is a list in the JSON if it is empty, too.
		Definitions: []Definition{}, Connections: []Connection{}, Permissions: []Permission{}, Environments: []Environment{},
		Documents: []Document{}, Checks: []Check{}, Bypasses: []Bypass{}, Warnings: []Warning{}, NotSeen: []string{}}}
	b.envs, b.byType = explain.Environments(p.Definitions)
	var unlisted error
	b.files, unlisted = files()
	for _, part := range []func() error{b.definitions, b.documents, b.environments, b.checks} {
		if err := part(); err != nil {
			return Report{}, p.Warnings, err
		}
	}
	b.connections()
	b.permissions()
	b.bypasses()
	b.warnings()
	b.notSeen(unlisted)
	return b.report, p.Warnings, nil
}

// Warning is one that rdk apply gives about the project.
type Warning struct {
	Code  string `json:"code"`
	File  string `json:"file,omitempty"`
	Line  int    `json:"line,omitempty"`
	Field string `json:"field,omitempty"`
	Text  string `json:"text"`
	Hint  string `json:"hint,omitempty"`
}

func (b *builder) warnings() {
	files := map[string]string{} // apply names a definition's file from rdk/
	for _, d := range b.all() {
		files[d.File] = fileOf(d)
	}
	for _, w := range b.project.Warnings {
		b.report.Warnings = append(b.report.Warnings, Warning{Code: w.Code, File: cmp.Or(files[w.File], w.File), Line: w.At, Field: w.Field, Text: w.Summary, Hint: w.Hint})
	}
}

// JSON is the report as one document on one line.
func (r Report) JSON() ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// all is every definition, each followed by the policies that it brings from another repository.
func (b *builder) all() []parse.Definition {
	var out []parse.Definition
	for _, d := range b.project.Definitions {
		out = append(append(out, d), d.Shared...)
	}
	return out
}

// fileOf is the file of a definition from the root of the repository.
func fileOf(d parse.Definition) string {
	if d.From != (parse.Source{}) {
		return d.File
	}
	return apply.DefsDir + "/" + d.File
}

// notSeen says what the report cannot have. unlisted is why the files could not be listed, or nil.
func (b *builder) notSeen(unlisted error) {
	add := func(format string, args ...any) {
		b.report.NotSeen = append(b.report.NotSeen, fmt.Sprintf(format, args...))
	}
	if b.byType {
		add("What holds in each environment: there are none yet, so each setting is given for each type of environment")
	}
	for _, d := range b.project.Definitions {
		if d.Kind == "terraform" {
			add("What the Terraform in terraform/%s creates", d.Name)
		}
	}
	for _, f := range b.files {
		_, below, _ := strings.Cut(f, workflows)
		switch {
		case strings.HasPrefix(f, "hooks/"):
			add("What the hook %s does", f)
		case below != "" && strings.HasPrefix(f, workflows) && !ownWorkflow(f):
			add("What the workflow %s does", f)
		}
	}
	for _, c := range b.report.Checks {
		if c.Type == accepted && c.Check == secretScanner {
			add("Why the findings in %s are accepted, as the text in it could have a secret", c.File)
			break
		}
	}
	for _, c := range b.report.Checks {
		if c.Type == ownSettings && c.Text == nil {
			add("What %s says, as the text in it could have a secret", c.File)
		}
	}
	if unlisted != nil {
		add("Comments that switch off a rule, the project's hooks, and workflows of its own: %v", unlisted)
	}
}
