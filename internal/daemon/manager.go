package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/quasidock/koma/internal/binaries"
	"github.com/quasidock/koma/internal/config"
	"github.com/quasidock/koma/internal/platform"
)

// Status describes the live state of koma's managed containerd daemon.
type Status struct {
	Running        bool      `json:"running"`
	StalePID       bool      `json:"stale_pid"`
	Reachable      bool      `json:"reachable"`
	PID            int       `json:"pid,omitempty"`
	StartedAt      time.Time `json:"started_at,omitempty"`
	Uptime         string    `json:"uptime,omitempty"`
	GRPCAddress    string    `json:"grpc_address"`
	TTRPCAddress   string    `json:"ttrpc_address"`
	ContainerdPath string    `json:"containerd_path,omitempty"`
	ConfigPath     string    `json:"config_path"`
	LogPath        string    `json:"log_path"`
	AutoStart      bool      `json:"auto_start"`
}

// StartOptions customizes daemon startup.
type StartOptions struct {
	Timeout time.Duration
}

// StopOptions customizes daemon shutdown.
type StopOptions struct {
	Timeout time.Duration
	Force   bool
}

// StopResult summarizes what Stop performed.
type StopResult struct {
	AlreadyStopped bool
	PID            int
	Forced         bool
	UnmanagedPipe  bool
}

// Manager supervises the user-space containerd daemon.
type Manager struct {
	Paths    platform.Paths
	Config   *config.KomaConfig
	Resolver *binaries.Resolver
	SelfExe  string
}

// NewManager creates a Manager wired to paths, cfg, and a binary resolver.
func NewManager(paths platform.Paths, cfg *config.KomaConfig) *Manager {
	return &Manager{
		Paths:    paths,
		Config:   cfg,
		Resolver: binaries.NewResolver(paths.BinDir, cfg.BinaryOverrides()),
	}
}

// Status inspects daemon.json, process liveness/identity, and IPC reachability.
func (m *Manager) Status(ctx context.Context) (*Status, error) {
	st := &Status{
		GRPCAddress:  m.Config.Daemon.GRPCAddress,
		TTRPCAddress: m.Config.Daemon.TTRPCAddress,
		ConfigPath:   m.Paths.ContainerdCfg,
		LogPath:      m.Paths.DaemonLogFile,
		AutoStart:    m.Config.Daemon.AutoStart,
	}

	if ctd, err := m.Resolver.Resolve(binaries.ToolContainerd); err == nil {
		st.ContainerdPath = ctd.Path
	}

	saved, err := LoadState(m.Paths.DaemonStateFile)
	if err != nil {
		return st, err
	}

	if saved != nil {
		info, ierr := platform.InspectProcess(saved.PID)
		if ierr == nil && MatchesProcess(saved, info) {
			st.Running = true
			st.PID = saved.PID
			st.StartedAt = saved.StartedAt
			if !saved.StartedAt.IsZero() {
				st.Uptime = time.Since(saved.StartedAt).Round(time.Second).String()
			}
			if saved.ExePath != "" {
				st.ContainerdPath = saved.ExePath
			}
		} else {
			st.StalePID = true
			st.PID = saved.PID
		}
	}

	dialCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if conn, derr := platform.DialEndpoint(dialCtx, m.Config.Daemon.GRPCAddress); derr == nil {
		_ = conn.Close()
		st.Reachable = true
	}

	return st, nil
}

// Start launches containerd in the background (detached) and waits until its
// IPC endpoint is ready to accept connections.
func (m *Manager) Start(ctx context.Context, opts StartOptions) (*Status, bool, error) {
	status, err := m.Status(ctx)
	if err != nil {
		return nil, false, err
	}
	if status.Running && status.Reachable {
		return status, false, nil
	}
	if status.Running && !status.Reachable {
		return status, false, fmt.Errorf("containerd (pid %d) is running but endpoint %s is not reachable; inspect `koma daemon logs` or run `koma daemon restart`", status.PID, status.GRPCAddress)
	}
	if status.StalePID {
		_ = RemoveState(m.Paths.DaemonStateFile)
	}
	if status.Reachable {
		return status, false, fmt.Errorf("endpoint %s is already listening (owned by an external process not tracked by koma)", status.GRPCAddress)
	}

	ctd, err := m.prepareLaunch(ctx)
	if err != nil {
		return nil, false, err
	}

	if err := RotateIfNeeded(m.Paths.DaemonLogFile, DefaultMaxLogBytes); err != nil {
		return nil, false, fmt.Errorf("rotate daemon log: %w", err)
	}
	logFile, err := os.OpenFile(m.Paths.DaemonLogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("open daemon log %s: %w", m.Paths.DaemonLogFile, err)
	}

	cmd := exec.Command(ctd.Path, "--config", m.Paths.ContainerdCfg)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = m.daemonEnv(ctd.Path)
	platform.ConfigureDetached(cmd)

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, false, fmt.Errorf("start containerd (%s): %w", ctd.Path, err)
	}
	// Child process inherited the log handle; close our handle immediately.
	_ = logFile.Close()

	pid := cmd.Process.Pid
	procInfo, _ := platform.InspectProcess(pid)
	saved := &State{
		PID:          pid,
		CreateTime:   procInfo.CreateTime,
		ExePath:      ctd.Path,
		GRPCAddress:  m.Config.Daemon.GRPCAddress,
		TTRPCAddress: m.Config.Daemon.TTRPCAddress,
		ConfigPath:   m.Paths.ContainerdCfg,
		LogPath:      m.Paths.DaemonLogFile,
		StartedAt:    time.Now().UTC(),
	}
	if procInfo.ExePath != "" {
		saved.ExePath = procInfo.ExePath
	}
	if err := SaveState(m.Paths.DaemonStateFile, saved); err != nil {
		_ = platform.ForceKill(pid)
		_ = cmd.Process.Release()
		return nil, false, err
	}
	// Release parent's process handle so the detached child is independent;
	// we monitor liveness via InspectProcess(pid).
	_ = cmd.Process.Release()

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = m.Config.StartTimeoutDuration()
	}

	if err := m.waitForReady(ctx, saved, timeout); err != nil {
		// Clean up failed/timed-out process if still running.
		if info, ierr := platform.InspectProcess(pid); ierr == nil && MatchesProcess(saved, info) {
			_ = platform.ForceKill(pid)
		}
		_ = RemoveState(m.Paths.DaemonStateFile)
		return nil, false, err
	}

	st, err := m.Status(ctx)
	return st, true, err
}

// RunForeground executes containerd attached to the current console/stdio until
// interrupted or canceled.
func (m *Manager) RunForeground(ctx context.Context, stdout, stderr io.Writer) error {
	status, err := m.Status(ctx)
	if err != nil {
		return err
	}
	if status.Running {
		return fmt.Errorf("containerd is already running (pid %d); stop it first with `koma daemon stop`", status.PID)
	}
	if status.StalePID {
		_ = RemoveState(m.Paths.DaemonStateFile)
	}

	ctd, err := m.prepareLaunch(ctx)
	if err != nil {
		return err
	}

	cmd := exec.Command(ctd.Path, "--config", m.Paths.ContainerdCfg)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = m.daemonEnv(ctd.Path)

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start containerd: %w", err)
	}

	pid := cmd.Process.Pid
	procInfo, _ := platform.InspectProcess(pid)
	saved := &State{
		PID:          pid,
		CreateTime:   procInfo.CreateTime,
		ExePath:      ctd.Path,
		GRPCAddress:  m.Config.Daemon.GRPCAddress,
		TTRPCAddress: m.Config.Daemon.TTRPCAddress,
		ConfigPath:   m.Paths.ContainerdCfg,
		LogPath:      m.Paths.DaemonLogFile,
		StartedAt:    time.Now().UTC(),
	}
	_ = SaveState(m.Paths.DaemonStateFile, saved)
	defer RemoveState(m.Paths.DaemonStateFile)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	select {
	case err := <-waitCh:
		return err
	case <-sigCh:
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case err := <-waitCh:
			return err
		case <-time.After(m.Config.StopTimeoutDuration()):
			_ = platform.ForceKill(pid)
			return <-waitCh
		}
	case <-ctx.Done():
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-waitCh:
			return ctx.Err()
		case <-time.After(m.Config.StopTimeoutDuration()):
			_ = platform.ForceKill(pid)
			<-waitCh
			return ctx.Err()
		}
	}
}

// Stop gracefully stops the managed containerd daemon (falling back to ForceKill
// if timeout elapses or opts.Force is true).
func (m *Manager) Stop(ctx context.Context, opts StopOptions) (*StopResult, error) {
	saved, err := LoadState(m.Paths.DaemonStateFile)
	if err != nil {
		return nil, err
	}
	if saved == nil {
		res := &StopResult{AlreadyStopped: true}
		dialCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		if conn, derr := platform.DialEndpoint(dialCtx, m.Config.Daemon.GRPCAddress); derr == nil {
			_ = conn.Close()
			res.UnmanagedPipe = true
		}
		return res, nil
	}

	info, err := platform.InspectProcess(saved.PID)
	if err != nil {
		return nil, fmt.Errorf("inspect daemon pid %d: %w", saved.PID, err)
	}
	if !MatchesProcess(saved, info) {
		_ = RemoveState(m.Paths.DaemonStateFile)
		return &StopResult{AlreadyStopped: true, PID: saved.PID}, nil
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = m.Config.StopTimeoutDuration()
	}

	res := &StopResult{PID: saved.PID}
	if !opts.Force {
		stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = platform.GracefulStop(stopCtx, saved.PID, m.SelfExe)
		cancel()

		if m.waitForExit(ctx, saved, timeout) {
			_ = RemoveState(m.Paths.DaemonStateFile)
			return res, nil
		}
	}

	// Fallback to forced termination.
	res.Forced = true
	if err := platform.ForceKill(saved.PID); err != nil {
		return res, fmt.Errorf("force stop pid %d: %w", saved.PID, err)
	}
	m.waitForExit(ctx, saved, 3*time.Second)
	_ = RemoveState(m.Paths.DaemonStateFile)
	return res, nil
}

// EnsureRunning starts the daemon if it is not already running and reachable.
func (m *Manager) EnsureRunning(ctx context.Context) (started bool, err error) {
	_, started, err = m.Start(ctx, StartOptions{})
	return started, err
}

func (m *Manager) prepareLaunch(ctx context.Context) (binaries.Resolved, error) {
	// Pre-create all directories BEFORE launching containerd so Windows
	// MkdirAllWithACL hits its existing-directory fast path and preserves user ACLs.
	if err := config.EnsureDirectories(m.Paths, m.Config); err != nil {
		return binaries.Resolved{}, err
	}

	ctd, err := m.Resolver.Resolve(binaries.ToolContainerd)
	if err != nil {
		return binaries.Resolved{}, err
	}

	schemaVersion := m.Config.Daemon.ConfigVersion
	if schemaVersion == 0 {
		ver, _ := binaries.ProbeVersion(ctx, ctd.Path)
		schemaVersion = config.DetectContainerdConfigVersion(ver)
	}
	if err := config.WriteRenderedConfigs(m.Paths, m.Config, schemaVersion); err != nil {
		return binaries.Resolved{}, err
	}

	return ctd, nil
}

func (m *Manager) daemonEnv(containerdPath string) []string {
	extra := binaries.ExtraPATHDirs(m.Paths.BinDir, m.Config.Storage.CNIBinDir, containerdPath)
	return prependPathEnv(os.Environ(), extra)
}

func prependPathEnv(base []string, extraDirs []string) []string {
	if len(extraDirs) == 0 {
		return base
	}
	prefix := strings.Join(extraDirs, string(os.PathListSeparator))
	out := make([]string, 0, len(base)+1)
	updated := false
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, "PATH") {
			if v != "" {
				out = append(out, k+"="+prefix+string(os.PathListSeparator)+v)
			} else {
				out = append(out, k+"="+prefix)
			}
			updated = true
		} else {
			out = append(out, kv)
		}
	}
	if !updated {
		out = append(out, "PATH="+prefix)
	}
	return out
}

func (m *Manager) waitForReady(ctx context.Context, saved *State, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	for {
		info, err := platform.InspectProcess(saved.PID)
		if err == nil && !MatchesProcess(saved, info) {
			snippet := FormatLogSnippet(saved.LogPath, 20)
			if snippet != "" {
				return fmt.Errorf("containerd exited prematurely during startup (see %s):\n%s", saved.LogPath, snippet)
			}
			return fmt.Errorf("containerd exited prematurely during startup (see %s)", saved.LogPath)
		}

		dialCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		conn, derr := platform.DialEndpoint(dialCtx, saved.GRPCAddress)
		cancel()
		if derr == nil {
			_ = conn.Close()
			// Optional gRPC sanity check when ctr is installed.
			if ctr, cerr := m.Resolver.Resolve(binaries.ToolCtr); cerr == nil {
				vctx, vcancel := context.WithTimeout(ctx, 2*time.Second)
				cmd := exec.CommandContext(vctx, ctr.Path, "--address", saved.GRPCAddress, "--connect-timeout", "2s", "version")
				_ = cmd.Run()
				vcancel()
			}
			return nil
		}

		if time.Now().After(deadline) {
			snippet := FormatLogSnippet(saved.LogPath, 20)
			if snippet != "" {
				return fmt.Errorf("timed out after %s waiting for containerd endpoint %s (see %s):\n%s", timeout, saved.GRPCAddress, saved.LogPath, snippet)
			}
			return fmt.Errorf("timed out after %s waiting for containerd endpoint %s (see %s)", timeout, saved.GRPCAddress, saved.LogPath)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (m *Manager) waitForExit(ctx context.Context, saved *State, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		info, err := platform.InspectProcess(saved.PID)
		if err != nil || !MatchesProcess(saved, info) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// ValidateConfigDump runs `containerd config dump --config <containerd.toml>` if
// containerd is installed to verify the generated TOML is accepted by containerd.
func (m *Manager) ValidateConfigDump(ctx context.Context) error {
	ctd, err := m.Resolver.Resolve(binaries.ToolContainerd)
	if err != nil {
		return err
	}
	vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(vctx, ctd.Path, "--config", m.Paths.ContainerdCfg, "config", "dump")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("containerd config dump failed (%s): %w\n%s", filepath.Base(ctd.Path), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ProbeServerVersion queries the running containerd server version via ctr.
func (m *Manager) ProbeServerVersion(ctx context.Context) (string, error) {
	ctr, err := m.Resolver.Resolve(binaries.ToolCtr)
	if err != nil {
		return "", err
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, ctr.Path, "--address", m.Config.Daemon.GRPCAddress, "--connect-timeout", "2s", "version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", errors.New(strings.TrimSpace(string(out)))
	}
	lines := strings.Split(string(out), "\n")
	inServer := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "Server:") {
			inServer = true
			continue
		}
		if inServer && strings.HasPrefix(trim, "Version:") {
			return binaries.ParseVersionOutput(strings.TrimPrefix(trim, "Version:")), nil
		}
	}
	return "", errors.New("server version not found in ctr version output")
}
