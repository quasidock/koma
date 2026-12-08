package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/quasidock/koma/internal/binaries"
	"github.com/quasidock/koma/internal/config"
	"github.com/quasidock/koma/internal/platform"
	"github.com/spf13/cobra"
)

func newInitCmd(app *App) *cobra.Command {
	var (
		force      bool
		pipeAddr   string
		namespace  string
		enableCRI  bool
		noAuto     bool
	)

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize user-space koma directories and containerd/nerdctl configs",
		Long: `Create user-writable storage directories (pre-created before containerd
runs so Windows MkdirAllWithACL cannot lock out the current user), write
koma.toml, and render containerd.toml and nerdctl.toml.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, cfgPath, err := app.resolvePaths()
			if err != nil {
				return err
			}

			if !force {
				if _, err := os.Stat(cfgPath); err == nil {
					return fmt.Errorf("config already exists at %s (pass --force to overwrite, or run `koma config render` to refresh generated configs)", cfgPath)
				} else if !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}

			ep := platform.DefaultEndpoint(platform.CurrentUsername())
			if strings.TrimSpace(pipeAddr) != "" {
				ep.GRPC = strings.TrimSpace(pipeAddr)
				ep.TTRPC = ep.GRPC + ".ttrpc"
			}

			cfg := config.Default(paths, ep)
			if strings.TrimSpace(namespace) != "" {
				cfg.Client.Namespace = strings.TrimSpace(namespace)
			}
			cfg.Daemon.EnableCRI = enableCRI
			if noAuto {
				cfg.Daemon.AutoStart = false
			}

			if err := config.EnsureDirectories(paths, cfg); err != nil {
				return err
			}
			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}

			resolver := binaries.NewResolver(paths.BinDir, cfg.BinaryOverrides())
			schemaVer := cfg.Daemon.ConfigVersion
			if schemaVer == 0 {
				if ctd, cerr := resolver.Resolve(binaries.ToolContainerd); cerr == nil {
					if v, verr := binaries.ProbeVersion(cmd.Context(), ctd.Path); verr == nil {
						schemaVer = config.DetectContainerdConfigVersion(v)
					}
				}
				if schemaVer == 0 {
					schemaVer = 4
				}
			}

			if err := config.WriteRenderedConfigs(paths, cfg, schemaVer); err != nil {
				return err
			}

			fmt.Fprintf(app.Out, "Initialized koma in user space:\n")
			fmt.Fprintf(app.Out, "  koma.toml:       %s\n", cfgPath)
			fmt.Fprintf(app.Out, "  containerd.toml: %s (schema v%d)\n", paths.ContainerdCfg, schemaVer)
			fmt.Fprintf(app.Out, "  nerdctl.toml:    %s\n", paths.NerdctlCfg)
			fmt.Fprintf(app.Out, "  gRPC endpoint:   %s\n", cfg.Daemon.GRPCAddress)
			fmt.Fprintf(app.Out, "  TTRPC endpoint:  %s\n", cfg.Daemon.TTRPCAddress)
			fmt.Fprintf(app.Out, "  storage root:    %s\n\n", cfg.Storage.Root)
			fmt.Fprintf(app.Out, "Next steps:\n")
			fmt.Fprintf(app.Out, "  koma doctor                    # verify binaries, ACLs, and host environment\n")
			fmt.Fprintf(app.Out, "  koma daemon start              # start user-space containerd\n")
			fmt.Fprintf(app.Out, "  koma env | Invoke-Expression   # wire plain `ctr` & `nerdctl` in PowerShell\n")
			return nil
		},
	}

	cmd.Flags().BoolVar(&force, "force", false, "Overwrite an existing koma.toml")
	cmd.Flags().StringVar(&pipeAddr, "pipe", "", "Override containerd gRPC pipe/socket address (ttrpc gets .ttrpc suffix)")
	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Default containerd namespace (default: default)")
	cmd.Flags().BoolVar(&enableCRI, "enable-cri", false, "Enable Kubernetes CRI plugins in containerd.toml")
	cmd.Flags().BoolVar(&noAuto, "disable-auto-start", false, "Set daemon.auto_start = false in koma.toml")
	return cmd
}
