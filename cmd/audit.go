package cmd

import (
	"os"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/audit"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitfiles"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/spf13/cobra"
)

func (a *app) auditCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "audit",
		Short: "List what is less safe than rdk's own defaults, or with --log-format=jsonl give a full report of the project",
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
			report, warnings, err := audit.Make(store, a.rdkVersion(), func() ([]string, error) { return gitfiles.List(wd) })
			for _, w := range warnings {
				a.log.Warn(w)
			}
			if err != nil {
				return err
			}
			report.InRun(os.Getenv)
			document, err := report.JSON()
			if err != nil {
				return err
			}
			text := diag.Diagnostic{Code: diag.CodeAudited, Summary: report.Text()}
			// The report is a document with a form of its own, so it is under a key of its own in the record.
			record := diag.Diagnostic{Code: diag.CodeAudited, Attrs: []diag.Attr{diag.JSON("audit_report", document)}}
			record.Summary, _, _ = strings.Cut(text.Summary, "\n")
			a.log.Answer(text, []diag.Diagnostic{record})
			return nil
		},
	}
}
