package cli

import (
	"github.com/quasidock/koma/internal/doctor"
	"github.com/spf13/cobra"
)

func newDoctorCmd(app *App) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose non-Admin containerd binaries, ACLs, configs, and daemon health",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, cfgPath, err := app.resolvePaths()
			if err != nil {
				return err
			}
			rep := doctor.Run(cmd.Context(), paths, cfgPath)
			if asJSON {
				if err := writeJSON(app.Out, rep); err != nil {
					return err
				}
			} else {
				doctor.FormatTable(rep, app.Out)
			}
			if rep.HasFailures() {
				return &ExitCodeError{Code: 1}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output diagnostic report as JSON")
	return cmd
}
