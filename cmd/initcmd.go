package cmd

import (
	"fmt"
	"os"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitremote"
	"github.com/jarrod-lowe/rdk/internal/initialize"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/spf13/cobra"
)

func (a *app) initCmd() *cobra.Command {
	var modulePath string
	c := &cobra.Command{
		Use:   "init",
		Short: "Initialise this directory as an rdk repository",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			store, err := repofs.New(wd)
			if err != nil {
				return err
			}
			res, err := initialize.Run(store, wd, initialize.Options{
				Module: modulePath,
				// Changed, not != "": --module "" was given, and is a mistake
				// to report rather than a request for the default.
				ModuleGiven: cmd.Flags().Changed("module"),
				LookupIDs:   gitremote.GitHubIDs,
			})
			if err != nil {
				return err
			}
			if res.ModuleIgnored {
				a.log.Result(diag.Diagnostic{
					Code:    diag.CodeModuleIgnored,
					Summary: "rdk init: go.mod already exists, so --module was ignored",
				})
			}
			// Warnings on stderr, before the summary, as apply does.
			for _, w := range res.Warnings {
				a.log.Warn(w)
			}
			summary := "rdk init: ready — edit rdk/config.yaml, then run 'rdk apply'"
			if res.GoModSeeded {
				summary = "rdk init: ready — edit rdk/config.yaml (go.mod is seeded too), then run 'rdk apply'"
			}
			if res.ProjectNameDiffers {
				summary += fmt.Sprintf(" (project name %q, made from the directory name: names are lowercase letters, digits and dashes)", res.ProjectName)
			}
			summary += deploymentNote(res.Deployment)
			a.log.Result(diag.Diagnostic{
				Code:    diag.CodeInitComplete,
				Summary: summary,
			})
			return nil
		},
	}
	c.Flags().StringVar(&modulePath, "module", "", "Go module path for the seeded go.mod (default: derived from the git remote origin)")
	return c
}

// deploymentNote is what the summary says about the origin repository's
// deployment file: what init did, and what is left for the user. It names the
// file and never the remote's URL.
func deploymentNote(d initialize.Deployment) string {
	switch d.Outcome {
	case initialize.DeploymentSeeded:
		return fmt.Sprintf("; %s is seeded for origin: add your AWS accounts and environments there", d.File)
	case initialize.DeploymentSeededWithoutIDs:
		return fmt.Sprintf("; %s is seeded for origin without the repository's GitHub ids (gh could not look them up): the file shows how to find them, and where to add your AWS accounts and environments", d.File)
	case initialize.DeploymentExists:
		return fmt.Sprintf("; %s already exists and was left alone", d.File)
	case initialize.DeploymentCaseDiffers:
		return fmt.Sprintf("; %s differs from origin only in capitalisation and was left alone (see the warning)", d.File)
	case initialize.DeploymentUnsupportedOrigin:
		return "; no deployment file was seeded: origin is not on github.com, the only host supported, so write rdk/deployments/github.com/<owner>/<repo>.yaml yourself"
	default:
		return "; no deployment file was seeded: there is no git remote 'origin' (git remote add origin <url>, then run 'rdk init' again, or write rdk/deployments/github.com/<owner>/<repo>.yaml yourself)"
	}
}
