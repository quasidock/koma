package cli

import (
	"github.com/quasidock/koma/internal/binaries"
	"github.com/spf13/cobra"
)

func newCtrCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:                "ctr [args...]",
		Short:              "Run ctr wired to koma's user-space containerd endpoint",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			code, err := app.execTool(cmd.Context(), binaries.ToolCtr, args)
			if err != nil || code != 0 {
				return &ExitCodeError{Code: code, Err: err}
			}
			return nil
		},
	}
}

func newNerdctlCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:                "nerdctl [args...]",
		Short:              "Run nerdctl wired to koma's isolated nerdctl.toml and containerd endpoint",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			code, err := app.execTool(cmd.Context(), binaries.ToolNerdctl, args)
			if err != nil || code != 0 {
				return &ExitCodeError{Code: code, Err: err}
			}
			return nil
		},
	}
}
