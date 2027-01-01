// Package dashboard is the dashboard resource kind: one page in the CloudWatch console with the
// alarms of the project, and graphs of what it is made of (DD-62). What belongs on the page is in the
// module of each kind that has something to show (kind.Shown). This module only arranges it.
package dashboard

import (
	"embed"
	"io/fs"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Kind is the dashboard resource kind.
type Kind struct {
	module fs.FS
}

// New returns the dashboard kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "dashboard" }

// Schema returns the dashboard kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: "dashboard",
		Description: "One page in the CloudWatch console with the project's alarms, and graphs of its CDNs, APIs, functions, queues, schedules, step functions, scheduled tests and tables. " +
			"rdk decides what is on it. A project can have one.",
		Data: schema.HandlesNoData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the dashboard's name in AWS from it.",
				Example:     "health"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this dashboard is for; feeds generated documentation.",
				Example:     "Whether the project is well"},
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// UsesProject marks the module as one that has the project's name in what it makes: the page's
// heading.
func (Kind) UsesProject() {}

// ShowsProject marks the kind as the one that gets what every other has to show.
func (Kind) ShowsProject() {}

// ModuleCall maps definition attrs to module inputs. The spine fills all the others.
func (Kind) ModuleCall(map[string]any) (map[string]any, error) {
	return map[string]any{"environment": "${var.environment.name}"}, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// NameNeeds is the dashboard's name. An account has one dashboard of a name, whatever the Region: its
// ARN has none. So two Regions of an account share the namespace.
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/API_PutDashboard.html
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("cloudwatch-dashboard", env.Account)
	if err != nil {
		return nil, err
	}
	return []naming.Need{{
		Input: "name", Label: "dashboard", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 255},
	}}, nil
}
