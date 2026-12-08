package cli

import (
	"fmt"
	"os/signal"
	"os"
	"strconv"
	"time"

	"github.com/quasidock/koma/internal/daemon"
	"github.com/quasidock/koma/internal/platform"
	"github.com/spf13/cobra"
)

func newDaemonCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "daemon",
		Aliases: []string{"d"},
		Short:   "Manage the user-space containerd daemon lifecycle",
	}

	cmd.AddCommand(
		newDaemonStartCmd(app),
		newDaemonStopCmd(app),
		newDaemonRestartCmd(app),
		newDaemonStatusCmd(app),
		newDaemonLogsCmd(app),
		newDaemonRunCmd(app),
	)
	return cmd
}

func newDaemonStartCmd(app *App) *cobra.Command {
	var (
		foreground bool
		timeout    time.Duration
	)
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start the user-space containerd daemon",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, _, cfg, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			mgr := daemon.NewManager(paths, cfg)
			if foreground {
				fmt.Fprintf(app.Err, "Starting containerd in foreground (endpoint %s)...\n", cfg.Daemon.GRPCAddress)
				return mgr.RunForeground(cmd.Context(), app.Out, app.Err)
			}

			st, started, err := mgr.Start(cmd.Context(), daemon.StartOptions{Timeout: timeout})
			if err != nil {
				return err
			}
			if !started {
				fmt.Fprintf(app.Out, "containerd is already running (pid %d, endpoint %s)\n", st.PID, st.GRPCAddress)
				return nil
			}
			fmt.Fprintf(app.Out, "Started containerd daemon:\n")
			fmt.Fprintf(app.Out, "  PID:      %d\n", st.PID)
			fmt.Fprintf(app.Out, "  Endpoint: %s\n", st.GRPCAddress)
			fmt.Fprintf(app.Out, "  Log file: %s\n", st.LogPath)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&foreground, "foreground", "f", false, "Run containerd attached to the current terminal")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Override startup readiness timeout (default from koma.toml)")
	return cmd
}

func newDaemonRunCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "run",
		Short: "Run containerd in the foreground (suitable for debugging or external supervisors)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, _, cfg, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			mgr := daemon.NewManager(paths, cfg)
			fmt.Fprintf(app.Err, "Running containerd in foreground (endpoint %s)...\n", cfg.Daemon.GRPCAddress)
			return mgr.RunForeground(cmd.Context(), app.Out, app.Err)
		},
	}
}

func newDaemonStopCmd(app *App) *cobra.Command {
	var (
		timeout time.Duration
		force   bool
	)
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the user-space containerd daemon cleanly",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, _, cfg, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			mgr := daemon.NewManager(paths, cfg)
			res, err := mgr.Stop(cmd.Context(), daemon.StopOptions{Timeout: timeout, Force: force})
			if err != nil {
				return err
			}
			if res.AlreadyStopped {
				if res.UnmanagedPipe {
					fmt.Fprintf(app.Out, "No koma-managed daemon tracked, though endpoint %s is listening externally.\n", cfg.Daemon.GRPCAddress)
					return nil
				}
				fmt.Fprintf(app.Out, "containerd daemon is already stopped.\n")
				return nil
			}
			if res.Forced {
				fmt.Fprintf(app.Out, "Force-stopped containerd daemon (pid %d).\n", res.PID)
			} else {
				fmt.Fprintf(app.Out, "Gracefully stopped containerd daemon (pid %d).\n", res.PID)
			}
			return nil
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Graceful shutdown timeout before force kill")
	cmd.Flags().BoolVar(&force, "force", false, "Terminate containerd immediately without graceful signal")
	return cmd
}

func newDaemonRestartCmd(app *App) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart the user-space containerd daemon",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, _, cfg, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			mgr := daemon.NewManager(paths, cfg)
			if _, err := mgr.Stop(cmd.Context(), daemon.StopOptions{Timeout: timeout}); err != nil {
				return err
			}
			st, _, err := mgr.Start(cmd.Context(), daemon.StartOptions{Timeout: timeout})
			if err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "Restarted containerd daemon (pid %d, endpoint %s).\n", st.PID, st.GRPCAddress)
			return nil
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Override stop/start timeout")
	return cmd
}

func newDaemonStatusCmd(app *App) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show daemon state, PID, uptime, and endpoint reachability",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, _, cfg, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			mgr := daemon.NewManager(paths, cfg)
			st, err := mgr.Status(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(app.Out, st)
			}
			state := "stopped"
			if st.Running {
				state = "running"
			} else if st.StalePID {
				state = fmt.Sprintf("stopped (stale pid %d)", st.PID)
			}
			fmt.Fprintf(app.Out, "Status:      %s\n", state)
			if st.Running {
				fmt.Fprintf(app.Out, "PID:         %d\n", st.PID)
				fmt.Fprintf(app.Out, "Uptime:      %s\n", st.Uptime)
			}
			fmt.Fprintf(app.Out, "Endpoint:    %s\n", st.GRPCAddress)
			fmt.Fprintf(app.Out, "Reachable:   %v\n", st.Reachable)
			if st.ContainerdPath != "" {
				fmt.Fprintf(app.Out, "Binary:      %s\n", st.ContainerdPath)
			}
			fmt.Fprintf(app.Out, "Config:      %s\n", st.ConfigPath)
			fmt.Fprintf(app.Out, "Log file:    %s\n", st.LogPath)
			fmt.Fprintf(app.Out, "Auto-start:  %v\n", st.AutoStart)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output status as JSON")
	return cmd
}

func newDaemonLogsCmd(app *App) *cobra.Command {
	var (
		lines  int
		follow bool
	)
	cmd := &cobra.Command{
		Use:   "logs",
		Short: "Display or follow containerd daemon logs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, _, _, _, err := app.loadConfig()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return daemon.TailFile(ctx, paths.DaemonLogFile, lines, follow, app.Out)
		},
	}
	cmd.Flags().IntVarP(&lines, "tail", "n", 100, "Number of lines to show from the end of the log (0 = all)")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Follow log output")
	return cmd
}

// newSignalBreakCmd implements the hidden internal Windows helper invoked by
// platform.GracefulStop to deliver CTRL_BREAK_EVENT to containerd's hidden console.
func newSignalBreakCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "__signal-break <pid>",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			pid, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid pid %q: %w", args[0], err)
			}
			return platform.SendCtrlBreak(pid)
		},
	}
}
