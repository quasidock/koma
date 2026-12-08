package cli

import (
	"fmt"

	"github.com/quasidock/koma/internal/install"
	"github.com/spf13/cobra"
)

func newInstallCmd(app *App) *cobra.Command {
	var (
		ctdVer  string
		nerdVer string
		cniVer  string
		force   bool
		dryRun  bool
	)

	cmd := &cobra.Command{
		Use:   "install [containerd|nerdctl|cni|all...]",
		Short: "Download and verify containerd stack binaries into user space",
		Long: `Downloads official GitHub release archives, verifies SHA-256 checksums,
and extracts binaries into koma's user-local bin directory without Admin.

When no components are specified, installs containerd (including ctr and
containerd-shim-runhcs-v1 on Windows) and nerdctl. Pass "cni" or "all" to
also install Windows CNI plugins (microsoft/windows-container-networking).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			paths, _, err := app.resolvePaths()
			if err != nil {
				return err
			}
			inst := install.NewInstaller(paths)
			results, err := inst.Install(cmd.Context(), install.Options{
				Components:        args,
				ContainerdVersion: ctdVer,
				NerdctlVersion:    nerdVer,
				CNIVersion:        cniVer,
				Force:             force,
				DryRun:            dryRun,
				Out:               app.Out,
			})
			if err != nil {
				return err
			}
			if !dryRun && len(results) > 0 {
				fmt.Fprintf(app.Out, "\nInstalled into %s (manifest: %s)\n", paths.BinDir, paths.ManifestFile)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&ctdVer, "containerd-version", "", "Pin containerd release tag (e.g. v2.4.3)")
	cmd.Flags().StringVar(&nerdVer, "nerdctl-version", "", "Pin nerdctl release tag (e.g. v2.4.3)")
	cmd.Flags().StringVar(&cniVer, "cni-version", "", "Pin windows-container-networking release tag (e.g. v0.3.3)")
	cmd.Flags().BoolVar(&force, "force", false, "Re-download and overwrite even if matching version is already installed")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Resolve release assets without downloading or modifying files")
	return cmd
}
