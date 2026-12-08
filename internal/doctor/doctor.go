package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/quasidock/koma/internal/binaries"
	"github.com/quasidock/koma/internal/config"
	"github.com/quasidock/koma/internal/daemon"
	"github.com/quasidock/koma/internal/platform"
)

// Summary counts checks by status.
type Summary struct {
	Pass int `json:"pass"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
	Info int `json:"info"`
}

// Report contains the complete diagnostic findings of `koma doctor`.
type Report struct {
	Checks  []platform.HostCheck `json:"checks"`
	Summary Summary              `json:"summary"`
}

// HasFailures reports whether any check failed.
func (r *Report) HasFailures() bool {
	return r.Summary.Fail > 0
}

func (r *Report) add(c platform.HostCheck) {
	r.Checks = append(r.Checks, c)
	switch c.Status {
	case platform.StatusPass:
		r.Summary.Pass++
	case platform.StatusWarn:
		r.Summary.Warn++
	case platform.StatusFail:
		r.Summary.Fail++
	default:
		r.Summary.Info++
	}
}

// Run executes the full diagnostic suite against paths (and optional custom config path).
func Run(ctx context.Context, paths platform.Paths, configPath string) *Report {
	if configPath == "" {
		configPath = paths.KomaConfig
	}
	rep := &Report{}

	// 1. Load or synthesize config so we inspect the real configured paths.
	cfg, cfgErr := config.Load(configPath, paths)
	cfgInitialized := cfgErr == nil
	if cfg == nil {
		cfg = config.Default(paths, platform.DefaultEndpoint(platform.CurrentUsername()))
	}

	// 2. Host & Windows runtime checks.
	for _, hc := range platform.CheckHostDiagnostics(paths) {
		rep.add(hc)
	}

	// 3. Stack binaries.
	resolver := binaries.NewResolver(paths.BinDir, cfg.BinaryOverrides())
	var ctdVersion string
	for _, item := range []struct {
		tool     binaries.Tool
		required bool
	}{
		{binaries.ToolContainerd, true},
		{binaries.ToolCtr, true},
		{binaries.ToolNerdctl, true},
	} {
		res, err := resolver.Resolve(item.tool)
		if err != nil {
			rep.add(platform.HostCheck{
				Category: "Binaries",
				Name:     string(item.tool),
				Status:   platform.StatusFail,
				Message:  fmt.Sprintf("%s not found", item.tool),
				Hint:     "Run `koma install` to download into user-local storage, or configure [binaries] in koma.toml.",
			})
			continue
		}
		ver, verr := binaries.ProbeVersion(ctx, res.Path)
		if item.tool == binaries.ToolContainerd && verr == nil {
			ctdVersion = ver
		}
		msg := fmt.Sprintf("%s (source=%s)", res.Path, res.Source)
		if ver != "" {
			msg = fmt.Sprintf("v%s at %s (source=%s)", ver, res.Path, res.Source)
		}
		rep.add(platform.HostCheck{
			Category: "Binaries",
			Name:     string(item.tool),
			Status:   platform.StatusPass,
			Message:  msg,
		})
	}

	if runtime.GOOS == "windows" {
		if shim, err := resolver.Resolve(binaries.ToolRunhcsShim); err == nil {
			rep.add(platform.HostCheck{
				Category: "Binaries",
				Name:     string(binaries.ToolRunhcsShim),
				Status:   platform.StatusPass,
				Message:  fmt.Sprintf("%s (source=%s)", shim.Path, shim.Source),
			})
		} else {
			rep.add(platform.HostCheck{
				Category: "Binaries",
				Name:     string(binaries.ToolRunhcsShim),
				Status:   platform.StatusWarn,
				Message:  "containerd-shim-runhcs-v1.exe not found",
				Hint:     "Run `koma install containerd` to bundle containerd-shim-runhcs-v1.exe alongside containerd.exe.",
			})
		}

		cniPlugins := binaries.ListCNIPlugins(cfg.Storage.CNIBinDir)
		if len(cniPlugins) > 0 {
			rep.add(platform.HostCheck{
				Category: "Binaries",
				Name:     "Windows CNI plugins",
				Status:   platform.StatusPass,
				Message:  fmt.Sprintf("%s (%s)", cfg.Storage.CNIBinDir, strings.Join(cniPlugins, ", ")),
			})
		} else {
			rep.add(platform.HostCheck{
				Category: "Binaries",
				Name:     "Windows CNI plugins",
				Status:   platform.StatusInfo,
				Message:  fmt.Sprintf("No CNI plugins in %s (optional unless running networked containers)", cfg.Storage.CNIBinDir),
				Hint:     "Run `koma install cni` to install nat.exe, sdnbridge.exe, and sdnoverlay.exe.",
			})
		}
	}

	// 4. Configuration checks.
	if cfgInitialized {
		rep.add(platform.HostCheck{
			Category: "Config",
			Name:     "koma.toml",
			Status:   platform.StatusPass,
			Message:  fmt.Sprintf("Loaded and valid (%s)", configPath),
		})
	} else if errors.Is(cfgErr, os.ErrNotExist) {
		rep.add(platform.HostCheck{
			Category: "Config",
			Name:     "koma.toml",
			Status:   platform.StatusWarn,
			Message:  fmt.Sprintf("Not initialized yet (%s)", configPath),
			Hint:     "Run `koma init` to generate koma.toml, containerd.toml, and nerdctl.toml.",
		})
	} else {
		rep.add(platform.HostCheck{
			Category: "Config",
			Name:     "koma.toml",
			Status:   platform.StatusFail,
			Message:  fmt.Sprintf("Invalid configuration: %v", cfgErr),
			Hint:     "Fix syntax/values in koma.toml or regenerate with `koma init --force`.",
		})
	}

	checkRenderedTOML(rep, "containerd.toml", paths.ContainerdCfg)
	checkRenderedTOML(rep, "nerdctl.toml", paths.NerdctlCfg)

	if ctdVersion != "" && cfgInitialized {
		expectedSchema := config.DetectContainerdConfigVersion(ctdVersion)
		if cfg.Daemon.ConfigVersion != 0 && cfg.Daemon.ConfigVersion != expectedSchema {
			rep.add(platform.HostCheck{
				Category: "Config",
				Name:     "containerd schema version",
				Status:   platform.StatusWarn,
				Message:  fmt.Sprintf("koma.toml pins config_version=%d while containerd v%s expects version=%d", cfg.Daemon.ConfigVersion, ctdVersion, expectedSchema),
				Hint:     "Set config_version = 0 in koma.toml to auto-detect.",
			})
		} else {
			rep.add(platform.HostCheck{
				Category: "Config",
				Name:     "containerd schema version",
				Status:   platform.StatusPass,
				Message:  fmt.Sprintf("Detected containerd v%s -> schema version = %d", ctdVersion, expectedSchema),
			})
		}
	}

	// 5. Storage & ACL health checks (defeating MkdirAllWithACL lockout).
	storageTargets := []struct {
		name string
		path string
	}{
		{"containerd root", cfg.Storage.Root},
		{"containerd state", cfg.Storage.State},
		{"containerd temp", cfg.Storage.Temp},
		{"containerd opt", cfg.Storage.Opt},
		{"nerdctl data_root", cfg.Storage.NerdctlDataRoot},
	}
	for _, st := range storageTargets {
		if st.path == "" {
			continue
		}
		if _, err := os.Stat(st.path); errors.Is(err, os.ErrNotExist) {
			rep.add(platform.HostCheck{
				Category: "Storage",
				Name:     st.name,
				Status:   platform.StatusInfo,
				Message:  fmt.Sprintf("%s (not created yet — koma will pre-create with user ACLs on init/start)", st.path),
			})
			continue
		}
		if err := platform.EnsureWritableDir(st.path); err != nil {
			rep.add(platform.HostCheck{
				Category: "Storage",
				Name:     st.name,
				Status:   platform.StatusFail,
				Message:  err.Error(),
				Hint:     "If locked by Windows containerd MkdirAllWithACL, delete the locked folder as Admin or configure a fresh path in koma.toml.",
			})
		} else {
			rep.add(platform.HostCheck{
				Category: "Storage",
				Name:     st.name,
				Status:   platform.StatusPass,
				Message:  fmt.Sprintf("Writable (%s)", st.path),
			})
		}
	}

	// 6. Daemon & IPC endpoint status.
	mgr := daemon.NewManager(paths, cfg)
	st, err := mgr.Status(ctx)
	if err != nil {
		rep.add(platform.HostCheck{
			Category: "Daemon",
			Name:     "Daemon state",
			Status:   platform.StatusWarn,
			Message:  fmt.Sprintf("Could not read daemon state: %v", err),
		})
	} else if st.Running && st.Reachable {
		rep.add(platform.HostCheck{
			Category: "Daemon",
			Name:     "containerd daemon",
			Status:   platform.StatusPass,
			Message:  fmt.Sprintf("Running (pid=%d, uptime=%s) and reachable at %s", st.PID, st.Uptime, st.GRPCAddress),
		})
	} else if st.Running && !st.Reachable {
		rep.add(platform.HostCheck{
			Category: "Daemon",
			Name:     "containerd daemon",
			Status:   platform.StatusFail,
			Message:  fmt.Sprintf("Running (pid=%d) but endpoint %s is unreachable", st.PID, st.GRPCAddress),
			Hint:     "Inspect `koma daemon logs` and restart via `koma daemon restart`.",
		})
	} else if st.StalePID {
		rep.add(platform.HostCheck{
			Category: "Daemon",
			Name:     "containerd daemon",
			Status:   platform.StatusWarn,
			Message:  fmt.Sprintf("Stale daemon.json found for exited pid %d", st.PID),
			Hint:     "Run `koma daemon start` (stale state will be cleaned up automatically).",
		})
	} else {
		rep.add(platform.HostCheck{
			Category: "Daemon",
			Name:     "containerd daemon",
			Status:   platform.StatusInfo,
			Message:  fmt.Sprintf("Stopped (configured endpoint: %s)", st.GRPCAddress),
			Hint:     "Run `koma daemon start` to start the user-space containerd daemon.",
		})
	}

	return rep
}

func checkRenderedTOML(rep *Report, name, path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			rep.add(platform.HostCheck{
				Category: "Config",
				Name:     name,
				Status:   platform.StatusInfo,
				Message:  fmt.Sprintf("Not generated yet (%s)", path),
				Hint:     "Run `koma init` or `koma config render`.",
			})
			return
		}
		rep.add(platform.HostCheck{
			Category: "Config",
			Name:     name,
			Status:   platform.StatusFail,
			Message:  fmt.Sprintf("Cannot read %s: %v", path, err),
		})
		return
	}
	var parsed map[string]any
	if err := toml.Unmarshal(raw, &parsed); err != nil {
		rep.add(platform.HostCheck{
			Category: "Config",
			Name:     name,
			Status:   platform.StatusFail,
			Message:  fmt.Sprintf("Invalid TOML in %s: %v", path, err),
			Hint:     "Regenerate with `koma config render`.",
		})
		return
	}
	rep.add(platform.HostCheck{
		Category: "Config",
		Name:     name,
		Status:   platform.StatusPass,
		Message:  fmt.Sprintf("Valid TOML (%s)", path),
	})
}

// FormatTable renders a human-friendly diagnostic summary to w.
func FormatTable(rep *Report, w io.Writer) {
	lastCat := ""
	for _, c := range rep.Checks {
		if c.Category != lastCat {
			if lastCat != "" {
				fmt.Fprintln(w)
			}
			fmt.Fprintf(w, "== %s ==\n", c.Category)
			lastCat = c.Category
		}
		badge := strings.ToUpper(string(c.Status))
		fmt.Fprintf(w, "  [%-4s] %-28s %s\n", badge, c.Name, c.Message)
		if c.Hint != "" {
			fmt.Fprintf(w, "         Hint: %s\n", c.Hint)
		}
	}
	fmt.Fprintf(w, "\nSummary: %d passed, %d warnings, %d failed, %d info\n",
		rep.Summary.Pass, rep.Summary.Warn, rep.Summary.Fail, rep.Summary.Info)
}
