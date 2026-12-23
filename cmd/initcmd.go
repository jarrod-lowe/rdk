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
			// Only the validated owner/name, never the remote URL it came from.
			if res.Repository != "" {
				summary += fmt.Sprintf(" (repository %s, from origin)", res.Repository)
			}
			switch {
			case res.IDsSeeded:
				summary += " (repository_id and repository_owner_id, from gh)"
			case res.IDsMissing:
				summary += fmt.Sprintf(" (gh could not look up GitHub's ids: fill in repository_id and repository_owner_id before you define an environment, from: gh api repos/%s --jq '.id, .owner.id')", res.Repository)
			}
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
