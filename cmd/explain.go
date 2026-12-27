package cmd

import (
	"os"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/explain"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/spf13/cobra"
)

func (a *app) explainCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "explain <resource>",
		Short: "Say what each setting of a resource is in each environment, and which file says so",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			store, err := repofs.New(wd)
			if err != nil {
				return err
			}
			lines, warnings, err := explain.Resource(store, apply.DefsDir, args[0])
			for _, w := range warnings {
				a.log.Warn(w)
			}
			if err != nil {
				return err
			}
			for _, l := range lines {
				a.log.Result(l)
			}
			return nil
		},
	}
}
