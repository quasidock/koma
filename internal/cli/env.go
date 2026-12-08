package cli

import (
	"fmt"

	"github.com/quasidock/koma/internal/binaries"
	"github.com/quasidock/koma/internal/runner"
	"github.com/spf13/cobra"
)

func newEnvCmd(app *App) *cobra.Command {
	var (
		shell string
		unset bool
	)

	cmd := &cobra.Command{
		Use:   "env",
		Short: "Print shell commands to wire plain ctr and nerdctl to koma",
		Long: `Outputs environment variable exports for your shell so you can invoke
plain ctr and nerdctl directly against koma's user-space containerd daemon.

Examples:
  PowerShell: koma env | Invoke-Expression
  Bash/Zsh:   eval "$(koma env --shell bash)"
  Fish:       koma env --shell fish | source`,
		RunE: func(_ *cobra.Command, _ []string) error {
			paths, _, cfg, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			resolver := binaries.NewResolver(paths.BinDir, cfg.BinaryOverrides())
			var ctdPath string
			if ctd, cerr := resolver.Resolve(binaries.ToolContainerd); cerr == nil {
				ctdPath = ctd.Path
			}
			extraDirs := binaries.ExtraPATHDirs(paths.BinDir, cfg.Storage.CNIBinDir, ctdPath)
			out, err := runner.FormatShellEnv(runner.ManagedEnv(paths, cfg), extraDirs, shell, unset)
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(app.Out, out)
			return err
		},
	}

	cmd.Flags().StringVar(&shell, "shell", "", "Target shell (powershell, pwsh, cmd, bash, sh, zsh, fish)")
	cmd.Flags().BoolVar(&unset, "unset", false, "Emit commands to unset koma environment variables")
	return cmd
}
