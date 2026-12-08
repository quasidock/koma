package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"

	"github.com/quasidock/koma/internal/binaries"
	"github.com/quasidock/koma/internal/config"
	"github.com/quasidock/koma/internal/daemon"
	"github.com/quasidock/koma/internal/platform"
)

// EnvEntry is a single environment variable key-value pair managed by koma.
type EnvEntry struct {
	Key   string
	Value string
}

// IOStreams binds stdio for passthrough execution (overridable in tests).
type IOStreams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

// ExecOptions configures a passthrough execution of ctr or nerdctl.
type ExecOptions struct {
	NoAutoStart bool
	Streams     IOStreams
}

// ManagedEnv returns the environment variables that wire ctr and nerdctl to
// koma's isolated user-space daemon and configuration.
func ManagedEnv(paths platform.Paths, cfg *config.KomaConfig) []EnvEntry {
	entries := []EnvEntry{
		{Key: "CONTAINERD_ADDRESS", Value: cfg.Daemon.GRPCAddress},
		{Key: "CONTAINERD_NAMESPACE", Value: cfg.Client.Namespace},
		{Key: "NERDCTL_TOML", Value: paths.NerdctlCfg},
	}
	if cfg.Storage.CNIBinDir != "" {
		entries = append(entries, EnvEntry{Key: "CNI_PATH", Value: cfg.Storage.CNIBinDir})
	}
	if cfg.Storage.CNIConfDir != "" {
		entries = append(entries, EnvEntry{Key: "NETCONFPATH", Value: cfg.Storage.CNIConfDir})
	}
	return entries
}

// BuildProcessEnv merges baseEnv with managedEntries and prepends extraPathDirs to PATH.
func BuildProcessEnv(baseEnv []string, managedEntries []EnvEntry, extraPathDirs []string) []string {
	overrides := make(map[string]string, len(managedEntries))
	for _, e := range managedEntries {
		overrides[strings.ToUpper(e.Key)] = e.Value
	}

	pathPrefix := strings.Join(extraPathDirs, string(os.PathListSeparator))
	seen := make(map[string]bool, len(managedEntries)+1)
	out := make([]string, 0, len(baseEnv)+len(managedEntries)+1)

	for _, kv := range baseEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		upper := strings.ToUpper(k)
		if upper == "PATH" && pathPrefix != "" {
			out = append(out, k+"="+prependUniquePath(pathPrefix, v))
			seen["PATH"] = true
			continue
		}
		if _, exists := overrides[upper]; exists {
			// Replace in-place using the canonical key later so we avoid duplicate keys.
			continue
		}
		out = append(out, kv)
	}

	if pathPrefix != "" && !seen["PATH"] {
		out = append(out, "PATH="+pathPrefix)
	}
	for _, e := range managedEntries {
		out = append(out, e.Key+"="+e.Value)
	}
	return out
}

func prependUniquePath(prefix, existing string) string {
	sep := string(os.PathListSeparator)
	var parts []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		for _, p := range strings.Split(raw, sep) {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			key := p
			if runtime.GOOS == "windows" {
				key = strings.ToLower(p)
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			parts = append(parts, p)
		}
	}
	add(prefix)
	add(existing)
	return strings.Join(parts, sep)
}

// FormatShellEnv formats koma's environment variables for eval in the target shell.
func FormatShellEnv(entries []EnvEntry, extraPathDirs []string, shell string, unset bool) (string, error) {
	sh := strings.ToLower(strings.TrimSpace(shell))
	if sh == "" {
		sh = platform.DefaultShell()
	}

	var b strings.Builder
	pathSep := string(os.PathListSeparator)
	pathPrefix := strings.Join(extraPathDirs, pathSep)

	switch sh {
	case "powershell", "pwsh", "ps":
		if unset {
			for _, e := range entries {
				fmt.Fprintf(&b, "Remove-Item Env:%s -ErrorAction SilentlyContinue\n", e.Key)
			}
			b.WriteString("# Run: koma env --unset | Invoke-Expression\n")
		} else {
			for _, e := range entries {
				fmt.Fprintf(&b, "$env:%s = '%s'\n", e.Key, escapePowerShellSingle(e.Value))
			}
			if pathPrefix != "" {
				fmt.Fprintf(&b, "$env:PATH = '%s' + [IO.Path]::PathSeparator + $env:PATH\n", escapePowerShellSingle(pathPrefix))
			}
			b.WriteString("# Run: koma env | Invoke-Expression\n")
		}
	case "cmd", "bat":
		if unset {
			for _, e := range entries {
				fmt.Fprintf(&b, "set \"%s=\"\n", e.Key)
			}
			b.WriteString("REM Run: for /f \"tokens=*\" %i in ('koma env --shell cmd --unset') do %i\n")
		} else {
			for _, e := range entries {
				fmt.Fprintf(&b, "set \"%s=%s\"\n", e.Key, e.Value)
			}
			if pathPrefix != "" {
				fmt.Fprintf(&b, "set \"PATH=%s;%%PATH%%\"\n", pathPrefix)
			}
			b.WriteString("REM Run: for /f \"tokens=*\" %i in ('koma env --shell cmd') do %i\n")
		}
	case "bash", "sh", "zsh":
		if unset {
			for _, e := range entries {
				fmt.Fprintf(&b, "unset %s\n", e.Key)
			}
			fmt.Fprintf(&b, "# Run: eval \"$(koma env --shell %s --unset)\"\n", sh)
		} else {
			for _, e := range entries {
				fmt.Fprintf(&b, "export %s='%s'\n", e.Key, escapePOSIXSingle(e.Value))
			}
			if pathPrefix != "" {
				fmt.Fprintf(&b, "export PATH='%s%s'\"$PATH\"\n", escapePOSIXSingle(pathPrefix), pathSep)
			}
			fmt.Fprintf(&b, "# Run: eval \"$(koma env --shell %s)\"\n", sh)
		}
	case "fish":
		if unset {
			for _, e := range entries {
				fmt.Fprintf(&b, "set -e %s\n", e.Key)
			}
			b.WriteString("# Run: koma env --shell fish --unset | source\n")
		} else {
			for _, e := range entries {
				fmt.Fprintf(&b, "set -gx %s '%s'\n", e.Key, escapeFishSingle(e.Value))
			}
			if len(extraPathDirs) > 0 {
				var quoted []string
				for _, d := range extraPathDirs {
					quoted = append(quoted, "'"+escapeFishSingle(d)+"'")
				}
				fmt.Fprintf(&b, "fish_add_path -p %s\n", strings.Join(quoted, " "))
			}
			b.WriteString("# Run: koma env --shell fish | source\n")
		}
	default:
		return "", fmt.Errorf("unsupported shell %q (supported: powershell, cmd, bash, sh, zsh, fish)", shell)
	}

	return b.String(), nil
}

func escapePowerShellSingle(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func escapePOSIXSingle(s string) string {
	return strings.ReplaceAll(s, "'", `'\''`)
}

func escapeFishSingle(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `'`, `\'`)
}

// Exec runs ctr or nerdctl with koma's isolated environment and stdio attached,
// returning the child process's exit code directly.
func Exec(ctx context.Context, mgr *daemon.Manager, tool binaries.Tool, args []string, opts ExecOptions) (int, error) {
	in := opts.Streams.In
	out := opts.Streams.Out
	errOut := opts.Streams.Err
	if in == nil {
		in = os.Stdin
	}
	if out == nil {
		out = os.Stdout
	}
	if errOut == nil {
		errOut = os.Stderr
	}

	resolved, err := mgr.Resolver.Resolve(tool)
	if err != nil {
		return 1, err
	}

	// Ensure rendered nerdctl.toml exists if we are invoking nerdctl.
	if tool == binaries.ToolNerdctl {
		if _, statErr := os.Stat(mgr.Paths.NerdctlCfg); errors.Is(statErr, os.ErrNotExist) {
			schemaVer := mgr.Config.Daemon.ConfigVersion
			if schemaVer == 0 {
				if ctd, cerr := mgr.Resolver.Resolve(binaries.ToolContainerd); cerr == nil {
					v, _ := binaries.ProbeVersion(ctx, ctd.Path)
					schemaVer = config.DetectContainerdConfigVersion(v)
				} else {
					schemaVer = 4
				}
			}
			_ = config.WriteRenderedConfigs(mgr.Paths, mgr.Config, schemaVer)
		}
	}

	if mgr.Config.Daemon.AutoStart && !opts.NoAutoStart && !isLocalOnlyInvocation(args) {
		started, err := mgr.EnsureRunning(ctx)
		if err != nil {
			return 1, fmt.Errorf("auto-start containerd failed (pass --no-auto-start to bypass): %w", err)
		}
		if started {
			if st, serr := mgr.Status(ctx); serr == nil && st.PID > 0 {
				fmt.Fprintf(errOut, "[koma] auto-started containerd daemon (pid %d, endpoint %s)\n", st.PID, st.GRPCAddress)
			}
		}
	}

	var ctdPath string
	if ctd, cerr := mgr.Resolver.Resolve(binaries.ToolContainerd); cerr == nil {
		ctdPath = ctd.Path
	}
	extraDirs := binaries.ExtraPATHDirs(mgr.Paths.BinDir, mgr.Config.Storage.CNIBinDir, ctdPath)
	env := BuildProcessEnv(os.Environ(), ManagedEnv(mgr.Paths, mgr.Config), extraDirs)

	cmd := exec.CommandContext(ctx, resolved.Path, args...)
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = errOut
	cmd.Env = env

	// Forward Ctrl+C cleanly while child is running instead of aborting parent early.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)
	go func() {
		for sig := range sigCh {
			if cmd.Process != nil {
				_ = cmd.Process.Signal(sig)
			}
		}
	}()

	err = cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 1, fmt.Errorf("execute %s: %w", resolved.Path, err)
}

// isLocalOnlyInvocation avoids booting containerd when the user only asks for
// local CLI help or shell completion.
func isLocalOnlyInvocation(args []string) bool {
	if len(args) == 0 {
		return true
	}
	for _, a := range args {
		switch a {
		case "-h", "--help":
			return true
		}
	}
	switch args[0] {
	case "help", "completion":
		return true
	}
	return false
}
