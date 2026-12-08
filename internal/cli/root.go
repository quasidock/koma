package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/quasidock/koma/internal/binaries"
	"github.com/quasidock/koma/internal/config"
	"github.com/quasidock/koma/internal/daemon"
	"github.com/quasidock/koma/internal/platform"
	"github.com/quasidock/koma/internal/runner"
	"github.com/spf13/cobra"
)

// GlobalOptions holds koma-scoped flags parsed before any subcommand.
type GlobalOptions struct {
	ConfigPath  string
	KomaHome    string
	NoAutoStart bool
}

// RouteKind identifies how a CLI invocation is dispatched.
type RouteKind int

const (
	RouteCobra RouteKind = iota
	RouteNerdctlProxy
)

// RouteDecision is the result of inspecting raw CLI arguments before Cobra.
type RouteDecision struct {
	Kind    RouteKind
	Global  GlobalOptions
	SubArgs []string
}

// ExitCodeError carries a child process exit code without re-printing an error banner.
type ExitCodeError struct {
	Code int
	Err  error
}

func (e *ExitCodeError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

func (e *ExitCodeError) Unwrap() error { return e.Err }

var reservedCommands = map[string]bool{
	"init":           true,
	"daemon":         true,
	"d":              true,
	"ctr":            true,
	"nerdctl":        true,
	"env":            true,
	"config":         true,
	"install":        true,
	"doctor":         true,
	"version":        true,
	"help":           true,
	"completion":     true,
	"__signal-break": true,
}

// RouteArgs parses koma-only prefix flags and decides whether to dispatch to
// Cobra (reserved koma command / root help) or forward verbatim to nerdctl.
func RouteArgs(args []string) (RouteDecision, error) {
	var opts GlobalOptions
	i := 0
	for i < len(args) {
		tok := args[i]
		switch {
		case tok == "--no-auto-start":
			opts.NoAutoStart = true
			i++
		case tok == "--koma-config":
			if i+1 >= len(args) {
				return RouteDecision{}, errors.New("--koma-config requires a file path argument")
			}
			opts.ConfigPath = args[i+1]
			i += 2
		case strings.HasPrefix(tok, "--koma-config="):
			opts.ConfigPath = strings.TrimPrefix(tok, "--koma-config=")
			i++
		case tok == "--koma-home":
			if i+1 >= len(args) {
				return RouteDecision{}, errors.New("--koma-home requires a directory path argument")
			}
			opts.KomaHome = args[i+1]
			i += 2
		case strings.HasPrefix(tok, "--koma-home="):
			opts.KomaHome = strings.TrimPrefix(tok, "--koma-home=")
			i++
		default:
			goto donePrefix
		}
	}

donePrefix:
	rest := args[i:]
	if len(rest) == 0 {
		return RouteDecision{Kind: RouteCobra, Global: opts, SubArgs: []string{"--help"}}, nil
	}

	first := rest[0]
	switch first {
	case "-h", "--help":
		return RouteDecision{Kind: RouteCobra, Global: opts, SubArgs: []string{"--help"}}, nil
	case "-v", "--version":
		return RouteDecision{Kind: RouteCobra, Global: opts, SubArgs: []string{"version"}}, nil
	}

	if reservedCommands[first] {
		return RouteDecision{Kind: RouteCobra, Global: opts, SubArgs: rest}, nil
	}

	// Any unrecognized subcommand (ps, run, images, pull, start, stop, logs, info, ...)
	// or leading nerdctl flag (-n k8s.io ps, --debug images) proxies directly to nerdctl.
	return RouteDecision{Kind: RouteNerdctlProxy, Global: opts, SubArgs: rest}, nil
}

// App bundles shared CLI runtime context for command handlers.
type App struct {
	Global GlobalOptions
	In     io.Reader
	Out    io.Writer
	Err    io.Writer
}

// Execute runs koma with raw CLI arguments (os.Args[1:]) and returns the process exit code.
func Execute(args []string) int {
	return ExecuteWithStreams(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// ExecuteWithStreams runs koma with custom IO streams (useful for tests).
func ExecuteWithStreams(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	decision, err := RouteArgs(args)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return 1
	}

	app := &App{
		Global: decision.Global,
		In:     in,
		Out:    out,
		Err:    errOut,
	}

	if decision.Kind == RouteNerdctlProxy {
		code, err := app.execTool(ctx, binaries.ToolNerdctl, decision.SubArgs)
		if err != nil {
			fmt.Fprintf(errOut, "Error: %v\n", err)
		}
		return code
	}

	rootCmd := newRootCmd(app)
	rootCmd.SetArgs(decision.SubArgs)
	rootCmd.SetIn(in)
	rootCmd.SetOut(out)
	rootCmd.SetErr(errOut)

	if err := rootCmd.ExecuteContext(ctx); err != nil {
		var exitErr *ExitCodeError
		if errors.As(err, &exitErr) {
			if exitErr.Err != nil {
				fmt.Fprintf(errOut, "Error: %v\n", exitErr.Err)
			}
			return exitErr.Code
		}
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return 1
	}
	return 0
}

func newRootCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "koma",
		Short: "Non-Admin (rootless) orchestrator for the containerd stack",
		Long: `koma (COntainer MAnager) orchestrates containerd, ctr, and nerdctl in
non-Admin ("rootless") user space — especially on Windows.

Any command not listed below (such as run, ps, images, pull, start, stop,
logs, info, compose) or leading nerdctl flag (-n k8s.io ps) is transparently
proxied to nerdctl with koma's isolated user-space daemon and environment.

Global koma prefix flags (must appear before the subcommand):
  --koma-home <dir>      Override root directory for all koma config/data/logs
  --koma-config <file>   Override path to koma.toml
  --no-auto-start        Do not auto-start containerd before ctr/nerdctl commands`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	cmd.AddCommand(
		newInitCmd(app),
		newDaemonCmd(app),
		newCtrCmd(app),
		newNerdctlCmd(app),
		newEnvCmd(app),
		newConfigCmd(app),
		newInstallCmd(app),
		newDoctorCmd(app),
		newVersionCmd(app),
		newSignalBreakCmd(),
	)

	return cmd
}

func (a *App) resolvePaths() (platform.Paths, string, error) {
	paths, err := platform.DefaultPaths(a.Global.KomaHome)
	if err != nil {
		return platform.Paths{}, "", err
	}
	cfgPath := a.Global.ConfigPath
	if cfgPath == "" {
		cfgPath = paths.KomaConfig
	}
	return paths, cfgPath, nil
}

func (a *App) loadConfig() (platform.Paths, string, *config.KomaConfig, bool, error) {
	paths, cfgPath, err := a.resolvePaths()
	if err != nil {
		return platform.Paths{}, "", nil, false, err
	}
	cfg, err := config.Load(cfgPath, paths)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			ep := platform.DefaultEndpoint(platform.CurrentUsername())
			return paths, cfgPath, config.Default(paths, ep), false, nil
		}
		return paths, cfgPath, nil, false, err
	}
	return paths, cfgPath, cfg, true, nil
}

func (a *App) execTool(ctx context.Context, tool binaries.Tool, args []string) (int, error) {
	paths, _, cfg, _, err := a.loadConfig()
	if err != nil {
		return 1, err
	}
	mgr := daemon.NewManager(paths, cfg)
	return runner.Exec(ctx, mgr, tool, args, runner.ExecOptions{
		NoAutoStart: a.Global.NoAutoStart,
		Streams: runner.IOStreams{
			In:  a.In,
			Out: a.Out,
			Err: a.Err,
		},
	})
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
