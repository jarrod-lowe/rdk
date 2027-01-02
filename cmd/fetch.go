package cmd

import (
	"os"

	"github.com/jarrod-lowe/rdk/internal/fetch"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/spf13/cobra"
)

func (a *app) fetchCmd() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "fetch [name...]",
		Short: "Get the files that definitions need from somewhere else, such as another project's OpenAPI document or another repository's policies or schemas, into rdk-fetched/",
		Long: "Get the files that definitions need from somewhere else, such as another project's OpenAPI document or another repository's policies or schemas, into rdk-fetched/.\n" +
			"With names, only those of these definitions. What is on github.com is got with gh, if it is there and has a login.\n" +
			"rdk apply never gets anything: it reads the copies, which belong in git.",
		RunE: func(cmd *cobra.Command, args []string) error {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			store, err := repofs.New(wd)
			if err != nil {
				return err
			}
			a.setStore(store) // so that Ctrl-C releases the lock, as in apply
			get, do := fetch.Getter(fetch.Download), fetch.Run
			if a.get != nil {
				get = a.get
			}
			if check {
				do = fetch.Check
			}
			report, err := do(cmd.Context(), store, get, args)
			for _, w := range report.Warnings {
				a.log.Warn(w)
			}
			for _, f := range report.Files {
				a.log.Result(f)
			}
			if err != nil {
				return err
			}
			if !check {
				for _, w := range ignoredByGit(wd) {
					a.log.Warn(w)
				}
			}
			a.log.Result(report.Done)
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "write nothing, and fail if what this project's connections name has changed or gone, or if the policies or schemas of another repository are not as that has them")
	return cmd
}
