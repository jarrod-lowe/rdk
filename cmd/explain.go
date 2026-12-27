package cmd

import (
	"os"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/explain"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/spf13/cobra"
)

func (a *app) explainCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "explain <resource> [environment]",
		Short: "Say what each setting of a resource is in each environment, or in one, and which file says so",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			store, err := repofs.New(wd)
			if err != nil {
				return err
			}
			env := ""
			if len(args) > 1 {
				if env = args[1]; env == "" {
					return diag.New(diag.Diagnostic{Code: diag.CodeInvalidFlag, Summary: "rdk explain: the name of the environment is empty", Hint: "leave it out to see every environment"})
				}
			}
			answer, warnings, err := explain.Resource(store, apply.DefsDir, args[0], env)
			for _, w := range warnings {
				a.log.Warn(w)
			}
			if err != nil {
				return err
			}
			a.log.Answer(answer.Text, answer.Records)
			return nil
		},
	}
}
