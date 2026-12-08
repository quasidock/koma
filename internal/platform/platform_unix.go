//go:build !windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// DefaultPaths returns XDG-compliant user-scoped paths on Unix systems, or
// roots everything under komaHome (or $KOMA_HOME) when specified.
func DefaultPaths(komaHome string) (Paths, error) {
	if strings.TrimSpace(komaHome) == "" {
		komaHome = strings.TrimSpace(os.Getenv("KOMA_HOME"))
	}
	if komaHome != "" {
		abs, err := filepath.Abs(komaHome)
		if err != nil {
			return Paths{}, fmt.Errorf("resolve KOMA_HOME %q: %w", komaHome, err)
		}
		return NewPaths(filepath.Join(abs, "config"), filepath.Join(abs, "data")), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("resolve home directory: %w", err)
	}
	cfgBase := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if cfgBase == "" {
		cfgBase = filepath.Join(home, ".config")
	}
	dataBase := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	if dataBase == "" {
		dataBase = filepath.Join(home, ".local", "share")
	}
	return NewPaths(filepath.Join(cfgBase, "koma"), filepath.Join(dataBase, "koma")), nil
}

// DefaultEndpoint returns user-scoped Unix domain socket paths.
func DefaultEndpoint(username string) Endpoint {
	runtimeDir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR"))
	if runtimeDir == "" {
		runtimeDir = filepath.Join(os.TempDir(), "koma-"+SanitizeIdentifier(username))
	} else {
		runtimeDir = filepath.Join(runtimeDir, "koma")
	}
	sock := filepath.Join(runtimeDir, "containerd.sock")
	return Endpoint{
		GRPC:  sock,
		TTRPC: sock + ".ttrpc",
	}
}

// DefaultSnapshotter returns the default containerd snapshotter for Unix hosts.
func DefaultSnapshotter() string {
	return "overlayfs"
}

// DefaultShell returns the default shell format for `koma env` on Unix.
func DefaultShell() string {
	shell := filepath.Base(os.Getenv("SHELL"))
	switch shell {
	case "fish", "zsh", "bash", "sh":
		return shell
	default:
		return "bash"
	}
}

// ExecutableName returns base unchanged on Unix systems.
func ExecutableName(base string) string {
	return base
}

// DialEndpoint dials a Unix domain socket with context support.
func DialEndpoint(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", strings.TrimPrefix(addr, "unix://"))
}

// ConfigureDetached places the daemon child process in a new session.
func ConfigureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// InspectProcess checks whether pid is alive using signal 0.
func InspectProcess(pid int) (ProcessInfo, error) {
	info := ProcessInfo{PID: pid}
	if pid <= 0 {
		return info, nil
	}
	err := syscall.Kill(pid, 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		info.Alive = true
		return info, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return info, nil
	}
	return info, err
}

// GracefulStop sends SIGTERM to pid on Unix systems.
func GracefulStop(_ context.Context, pid int, _ string) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}

// SendCtrlBreak is Windows-only and not used on Unix.
func SendCtrlBreak(_ int) error {
	return errors.New("SendCtrlBreak is only supported on Windows")
}

// ForceKill sends SIGKILL to pid on Unix systems.
func ForceKill(pid int) error {
	if pid <= 0 {
		return nil
	}
	err := syscall.Kill(pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// CheckHostDiagnostics reports basic Unix host information.
func CheckHostDiagnostics(_ Paths) []HostCheck {
	status := StatusPass
	msg := fmt.Sprintf("Non-root user (uid=%d, user=%s)", os.Geteuid(), CurrentUsername())
	if os.Geteuid() == 0 {
		status = StatusWarn
		msg = "Running as root (uid=0); koma is intended for rootless non-admin usage"
	}
	return []HostCheck{
		{
			Category: "Host",
			Name:     "Execution context",
			Status:   status,
			Message:  msg,
		},
	}
}
