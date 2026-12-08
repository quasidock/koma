package cli

import (
	"fmt"
	"os"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/quasidock/koma/internal/binaries"
	"github.com/quasidock/koma/internal/config"
	"github.com/quasidock/koma/internal/daemon"
	"github.com/spf13/cobra"
)

func newConfigCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect, render, and validate koma, containerd, and nerdctl configs",
	}

	cmd.AddCommand(
		newConfigShowCmd(app),
		newConfigPathCmd(app),
		newConfigRenderCmd(app),
		newConfigValidateCmd(app),
	)
	return cmd
}

func newConfigShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Print the effective koma configuration as TOML",
		RunE: func(_ *cobra.Command, _ []string) error {
			_, _, cfg, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			return toml.NewEncoder(app.Out).Encode(cfg)
		},
	}
}

func newConfigPathCmd(app *App) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "path",
		Short: "Print all koma-managed configuration, data, log, and IPC paths",
		RunE: func(_ *cobra.Command, _ []string) error {
			paths, cfgPath, cfg, initialized, err := app.loadConfig()
			if err != nil {
				return err
			}
			payload := struct {
				Initialized bool   `json:"initialized"`
				KomaConfig  string `json:"koma_config"`
				Containerd  string `json:"containerd_config"`
				Nerdctl     string `json:"nerdctl_config"`
				GRPCAddress string `json:"grpc_address"`
				TTRPCAddr   string `json:"ttrpc_address"`
				Root        string `json:"root"`
				State       string `json:"state"`
				Temp        string `json:"temp"`
				Opt         string `json:"opt"`
				NerdctlRoot string `json:"nerdctl_data_root"`
				BinDir      string `json:"bin_dir"`
				CNIBinDir   string `json:"cni_bin_dir"`
				CNIConfDir  string `json:"cni_conf_dir"`
				CertsDir    string `json:"certs_dir"`
				ConfDDir    string `json:"conf_d_dir"`
				LogFile     string `json:"log_file"`
				StateFile   string `json:"daemon_state_file"`
			}{
				Initialized: initialized,
				KomaConfig:  cfgPath,
				Containerd:  paths.ContainerdCfg,
				Nerdctl:     paths.NerdctlCfg,
				GRPCAddress: cfg.Daemon.GRPCAddress,
				TTRPCAddr:   cfg.Daemon.TTRPCAddress,
				Root:        cfg.Storage.Root,
				State:       cfg.Storage.State,
				Temp:        cfg.Storage.Temp,
				Opt:         cfg.Storage.Opt,
				NerdctlRoot: cfg.Storage.NerdctlDataRoot,
				BinDir:      paths.BinDir,
				CNIBinDir:   cfg.Storage.CNIBinDir,
				CNIConfDir:  cfg.Storage.CNIConfDir,
				CertsDir:    cfg.Storage.CertsDir,
				ConfDDir:    cfg.Storage.ConfDDir,
				LogFile:     paths.DaemonLogFile,
				StateFile:   paths.DaemonStateFile,
			}
			if asJSON {
				return writeJSON(app.Out, payload)
			}
			fmt.Fprintf(app.Out, "Initialized:       %v\n", payload.Initialized)
			fmt.Fprintf(app.Out, "koma.toml:         %s\n", payload.KomaConfig)
			fmt.Fprintf(app.Out, "containerd.toml:   %s\n", payload.Containerd)
			fmt.Fprintf(app.Out, "nerdctl.toml:      %s\n", payload.Nerdctl)
			fmt.Fprintf(app.Out, "gRPC endpoint:     %s\n", payload.GRPCAddress)
			fmt.Fprintf(app.Out, "TTRPC endpoint:    %s\n", payload.TTRPCAddr)
			fmt.Fprintf(app.Out, "containerd root:   %s\n", payload.Root)
			fmt.Fprintf(app.Out, "containerd state:  %s\n", payload.State)
			fmt.Fprintf(app.Out, "containerd temp:   %s\n", payload.Temp)
			fmt.Fprintf(app.Out, "containerd opt:    %s\n", payload.Opt)
			fmt.Fprintf(app.Out, "nerdctl data_root: %s\n", payload.NerdctlRoot)
			fmt.Fprintf(app.Out, "bin dir:           %s\n", payload.BinDir)
			fmt.Fprintf(app.Out, "CNI bin dir:       %s\n", payload.CNIBinDir)
			fmt.Fprintf(app.Out, "CNI conf dir:      %s\n", payload.CNIConfDir)
			fmt.Fprintf(app.Out, "certs.d dir:       %s\n", payload.CertsDir)
			fmt.Fprintf(app.Out, "conf.d dir:        %s\n", payload.ConfDDir)
			fmt.Fprintf(app.Out, "daemon log:        %s\n", payload.LogFile)
			fmt.Fprintf(app.Out, "daemon state:      %s\n", payload.StateFile)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output paths as JSON")
	return cmd
}

func newConfigRenderCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "render",
		Short: "Regenerate containerd.toml and nerdctl.toml from koma.toml",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, _, cfg, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			if err := config.EnsureDirectories(paths, cfg); err != nil {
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
			fmt.Fprintf(app.Out, "Rendered configs (containerd schema v%d):\n", schemaVer)
			fmt.Fprintf(app.Out, "  %s\n", paths.ContainerdCfg)
			fmt.Fprintf(app.Out, "  %s\n", paths.NerdctlCfg)
			return nil
		},
	}
}

func newConfigValidateCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Validate koma.toml, rendered TOML files, and containerd config dump",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, cfgPath, cfg, initialized, err := app.loadConfig()
			if err != nil {
				return err
			}
			if !initialized {
				return fmt.Errorf("koma.toml does not exist at %s (run `koma init` first)", cfgPath)
			}
			if err := cfg.Validate(); err != nil {
				return err
			}
			for _, f := range []string{paths.ContainerdCfg, paths.NerdctlCfg} {
				raw, err := os.ReadFile(f)
				if err != nil {
					return fmt.Errorf("read %s: %w (run `koma config render`)", f, err)
				}
				var parsed map[string]any
				if err := toml.Unmarshal(raw, &parsed); err != nil {
					return fmt.Errorf("invalid TOML in %s: %w", f, err)
				}
			}

			mgr := daemon.NewManager(paths, cfg)
			if err := mgr.ValidateConfigDump(cmd.Context()); err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "Configuration is valid (koma.toml, containerd.toml, nerdctl.toml, and `containerd config dump` passed).\n")
			return nil
		},
	}
}
