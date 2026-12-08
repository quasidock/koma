package cli

import (
	"fmt"
	"runtime"

	"github.com/quasidock/koma/internal/binaries"
	"github.com/quasidock/koma/internal/daemon"
	"github.com/quasidock/koma/internal/version"
	"github.com/spf13/cobra"
)

func newVersionCmd(app *App) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Show koma version and detected containerd stack versions",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, _, cfg, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			resolver := binaries.NewResolver(paths.BinDir, cfg.BinaryOverrides())
			mgr := daemon.NewManager(paths, cfg)

			type toolInfo struct {
				Version string `json:"version,omitempty"`
				Path    string `json:"path,omitempty"`
				Source  string `json:"source,omitempty"`
			}
			info := struct {
				Koma       string   `json:"koma"`
				GoVersion  string   `json:"go_version"`
				OSArch     string   `json:"os_arch"`
				Containerd toolInfo `json:"containerd"`
				Ctr        toolInfo `json:"ctr"`
				Nerdctl    toolInfo `json:"nerdctl"`
				Server     string   `json:"server,omitempty"`
			}{
				Koma:      version.String(),
				GoVersion: runtime.Version(),
				OSArch:    runtime.GOOS + "/" + runtime.GOARCH,
			}

			probe := func(t binaries.Tool) toolInfo {
				res, err := resolver.Resolve(t)
				if err != nil {
					return toolInfo{}
				}
				ver, _ := binaries.ProbeVersion(cmd.Context(), res.Path)
				return toolInfo{Version: ver, Path: res.Path, Source: string(res.Source)}
			}
			info.Containerd = probe(binaries.ToolContainerd)
			info.Ctr = probe(binaries.ToolCtr)
			info.Nerdctl = probe(binaries.ToolNerdctl)

			if st, serr := mgr.Status(cmd.Context()); serr == nil && st.Reachable {
				if sv, verr := mgr.ProbeServerVersion(cmd.Context()); verr == nil {
					info.Server = sv
				}
			}

			if asJSON {
				return writeJSON(app.Out, info)
			}

			fmt.Fprintf(app.Out, "koma:       %s (%s, %s)\n", info.Koma, info.OSArch, info.GoVersion)
			printTool := func(label string, ti toolInfo) {
				if ti.Path == "" {
					fmt.Fprintf(app.Out, "%-11s not installed\n", label+":")
					return
				}
				v := ti.Version
				if v == "" {
					v = "unknown"
				}
				fmt.Fprintf(app.Out, "%-11s v%s (%s, source=%s)\n", label+":", v, ti.Path, ti.Source)
			}
			printTool("containerd", info.Containerd)
			printTool("ctr", info.Ctr)
			printTool("nerdctl", info.Nerdctl)
			if info.Server != "" {
				fmt.Fprintf(app.Out, "daemon:     v%s (reachable at %s)\n", info.Server, cfg.Daemon.GRPCAddress)
			} else {
				fmt.Fprintf(app.Out, "daemon:     stopped\n")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output version information as JSON")
	return cmd
}
