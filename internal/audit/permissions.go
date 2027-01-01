package audit

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/perm"
)

// Permission is one statement that an author wrote, for the deployment or for what runs.
type Permission struct {
	Definition string `json:"definition"`
	File       string `json:"file"`
	// For is deploying, or running.
	For string `json:"for"`
	// Profile and Description are of what connections can ask a definition for.
	Profile     string                         `json:"profile,omitempty"`
	Description string                         `json:"description,omitempty"`
	Label       string                         `json:"label,omitempty"`
	Actions     []string                       `json:"actions"`
	Resources   []string                       `json:"resources"`
	Condition   map[string]map[string][]string `json:"condition,omitempty"`
	// WithoutTags says that rdk does not hold the statement to the project's own resources, and Reason is why.
	WithoutTags bool    `json:"without_tags"`
	Reason      *string `json:"reason"`

	setting string
}

const (
	deploying = "deploying"
	running   = "running"
)

// permissions are as they are written, each with its own reason: what rdk asks an administrator to approve joins
// those that are alike.
func (b *builder) permissions() {
	kinds := map[string]string{}
	for _, d := range b.project.Definitions {
		kinds[d.Name] = d.Kind
	}
	add := func(p Permission, s perm.Statement) {
		p.Label, p.Actions, p.Resources, p.Condition, p.WithoutTags, p.Reason = s.Label, s.Actions, s.Resources, condition(s.Condition), s.Untagged, reason(s.Reason)
		p.File = apply.DefsDir + "/" + p.File
		p.setting += fmt.Sprintf("[%d]", s.Index)
		b.report.Permissions = append(b.report.Permissions, p)
	}
	for _, d := range generate.Declared(b.project.Definitions) {
		for _, s := range d.Statements {
			add(Permission{Definition: d.Definition, File: d.File, For: deploying, setting: perm.Field}, s)
		}
	}
	for _, p := range generate.Profiles(b.project.Definitions) {
		at := "access." + p.Name + ".statements"
		if kinds[p.Definition] != "terraform" {
			at = p.Name // a step function has them in a field of its own
		}
		for _, s := range p.Statements {
			add(Permission{Definition: p.Definition, File: p.File, For: running, Profile: p.Name, Description: p.Description, setting: at}, s)
		}
	}
}

// reason is null in the JSON if there is none, so that its lack shows.
func reason(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func condition(operators []perm.Operator) map[string]map[string][]string {
	if len(operators) == 0 {
		return nil
	}
	out := map[string]map[string][]string{}
	for _, o := range operators {
		out[o.Name] = map[string][]string{}
		for _, k := range o.Keys {
			out[o.Name][k.Name] = k.Values
		}
	}
	return out
}
