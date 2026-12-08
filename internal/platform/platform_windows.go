//go:build windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	stillActiveExitCode = 259
	// DETACHED_PROCESS ensures the CTRL_BREAK helper starts with no console
	// attached, so AttachConsole can bind cleanly to the target daemon console
	// without disturbing the caller's terminal.
	detachedProcessFlag = 0x00000008
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procFreeConsole          = kernel32.NewProc("FreeConsole")
	procAttachConsole        = kernel32.NewProc("AttachConsole")
	procSetConsoleCtrlHandle = kernel32.NewProc("SetConsoleCtrlHandler")
	procGenConsoleCtrlEvent  = kernel32.NewProc("GenerateConsoleCtrlEvent")
)

// DefaultPaths returns the default Windows user-scoped koma paths, or roots
// everything under komaHome (or $KOMA_HOME) when specified.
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

	userConfigDir, err := os.UserConfigDir()
	if err != nil {
		return Paths{}, fmt.Errorf("resolve user config dir: %w", err)
	}
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localAppData == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Paths{}, fmt.Errorf("resolve LOCALAPPDATA fallback: %w", err)
		}
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	return NewPaths(filepath.Join(userConfigDir, "koma"), filepath.Join(localAppData, "koma")), nil
}

// DefaultEndpoint returns isolated user-scoped Windows named pipe addresses.
func DefaultEndpoint(username string) Endpoint {
	base := `\\.\pipe\koma-containerd-` + SanitizeIdentifier(username)
	return Endpoint{
		GRPC:  base,
		TTRPC: base + ".ttrpc",
	}
}

// DefaultSnapshotter returns the default containerd snapshotter for Windows.
func DefaultSnapshotter() string {
	return "windows"
}

// DefaultShell returns the default shell format for `koma env` on Windows.
func DefaultShell() string {
	return "powershell"
}

// ExecutableName appends the Windows .exe extension if not already present.
func ExecutableName(base string) string {
	if strings.HasSuffix(strings.ToLower(base), ".exe") {
		return base
	}
	return base + ".exe"
}

// DialEndpoint dials a Windows named pipe endpoint with context support.
func DialEndpoint(ctx context.Context, addr string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, addr)
}

// ConfigureDetached configures cmd to run as a background Windows process in
// its own hidden console process group so CTRL_BREAK_EVENT can stop it cleanly.
func ConfigureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
	}
}

// InspectProcess checks whether pid is running and retrieves its creation time
// and executable path using non-privileged PROCESS_QUERY_LIMITED_INFORMATION.
func InspectProcess(pid int) (ProcessInfo, error) {
	info := ProcessInfo{PID: pid}
	if pid <= 0 {
		return info, nil
	}

	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return info, nil
		}
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			// Process exists but belongs to another security context (e.g. SYSTEM);
			// return Alive=true with empty metadata so identity checks reject it safely.
			info.Alive = true
			return info, nil
		}
		return info, err
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err == nil {
		info.Alive = exitCode == stillActiveExitCode
	}

	var creation, exitT, kernel, userT windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exitT, &kernel, &userT); err == nil {
		info.CreateTime = time.Unix(0, creation.Nanoseconds()).UTC()
	}

	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err == nil && size > 0 {
		info.ExePath = windows.UTF16ToString(buf[:size])
	}

	return info, nil
}

// GracefulStop sends CTRL_BREAK_EVENT to pid via a detached helper invocation
// of selfExe (`koma __signal-break <pid>`) so the caller's console is untouched.
func GracefulStop(ctx context.Context, pid int, selfExe string) error {
	if selfExe == "" {
		var err error
		selfExe, err = os.Executable()
		if err != nil {
			return fmt.Errorf("resolve current executable for graceful stop: %w", err)
		}
	}
	cmd := exec.CommandContext(ctx, selfExe, "__signal-break", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: detachedProcessFlag,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("signal CTRL_BREAK to pid %d: %s (%w)", pid, msg, err)
		}
		return fmt.Errorf("signal CTRL_BREAK to pid %d: %w", pid, err)
	}
	return nil
}

// SendCtrlBreak attaches to the hidden console of pid and emits CTRL_BREAK_EVENT.
// It is intended to run inside a detached helper process (`koma __signal-break`).
func SendCtrlBreak(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid pid %d", pid)
	}

	// Ensure we have no attached console before attaching to the target process.
	_, _, _ = procFreeConsole.Call()

	r, _, err := procAttachConsole.Call(uintptr(uint32(pid)))
	if r == 0 {
		return fmt.Errorf("AttachConsole(%d): %w", pid, err)
	}
	defer procFreeConsole.Call()

	// Install a console control handler that swallows CTRL_BREAK_EVENT in this
	// helper process so it exits cleanly with code 0 after signaling the target.
	handler := syscall.NewCallback(func(ctrlType uintptr) uintptr {
		return 1
	})
	_, _, _ = procSetConsoleCtrlHandle.Call(handler, 1)

	r, _, err = procGenConsoleCtrlEvent.Call(uintptr(windows.CTRL_BREAK_EVENT), uintptr(uint32(pid)))
	if r == 0 {
		return fmt.Errorf("GenerateConsoleCtrlEvent(CTRL_BREAK_EVENT, %d): %w", pid, err)
	}

	// Give the console control dispatch thread a moment to settle before exit.
	time.Sleep(50 * time.Millisecond)
	return nil
}

// ForceKill terminates pid immediately using TerminateProcess.
func ForceKill(pid int) error {
	if pid <= 0 {
		return nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil
		}
		return fmt.Errorf("OpenProcess(%d): %w", pid, err)
	}
	defer windows.CloseHandle(h)

	if err := windows.TerminateProcess(h, 1); err != nil {
		return fmt.Errorf("TerminateProcess(%d): %w", pid, err)
	}
	return nil
}

// CheckHostDiagnostics runs Windows-specific checks for `koma doctor`.
func CheckHostDiagnostics(paths Paths) []HostCheck {
	var checks []HostCheck

	// 1. OS version & privilege context.
	maj, min, build := windows.RtlGetNtVersionNumbers()
	elevated := windows.GetCurrentProcessToken().IsElevated()
	if elevated {
		checks = append(checks, HostCheck{
			Category: "Host",
			Name:     "Execution context",
			Status:   StatusWarn,
			Message:  fmt.Sprintf("Windows %d.%d (build %d) — running elevated (Administrator)", maj, min, build),
			Hint:     "koma is designed for non-Admin usage; running elevated is unnecessary and can leave Admin-owned files in user dirs.",
		})
	} else {
		checks = append(checks, HostCheck{
			Category: "Host",
			Name:     "Execution context",
			Status:   StatusPass,
			Message:  fmt.Sprintf("Windows %d.%d (build %d) — standard non-Admin user (%s)", maj, min, build, CurrentUsername()),
		})
	}

	// 2. NTFS filesystem check for containerd root.
	checks = append(checks, checkNTFSVolume(paths.ContainerdRoot))

	// 3. System containerd service isolation check.
	checks = append(checks, checkSystemContainerdPipe())

	// 4. HCS (vmcompute) service advisory.
	checks = append(checks, checkHCSService())

	// 5. Windows layer-unpacking privileges advisory (SeBackupPrivilege / SeRestorePrivilege).
	checks = append(checks, checkWindowsLayerPrivileges())

	return checks
}

func checkNTFSVolume(targetPath string) HostCheck {
	probe := targetPath
	for {
		if _, err := os.Stat(probe); err == nil {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}

	pathPtr, err := windows.UTF16PtrFromString(probe)
	if err != nil {
		return HostCheck{
			Category: "Host",
			Name:     "Storage volume filesystem",
			Status:   StatusWarn,
			Message:  fmt.Sprintf("Could not inspect volume for %s: %v", probe, err),
		}
	}

	volBuf := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(pathPtr, &volBuf[0], uint32(len(volBuf))); err != nil {
		return HostCheck{
			Category: "Host",
			Name:     "Storage volume filesystem",
			Status:   StatusWarn,
			Message:  fmt.Sprintf("Could not determine volume root for %s: %v", probe, err),
		}
	}

	fsNameBuf := make([]uint16, windows.MAX_PATH+1)
	var serial, maxCompLen, fsFlags uint32
	if err := windows.GetVolumeInformation(&volBuf[0], nil, 0, &serial, &maxCompLen, &fsFlags, &fsNameBuf[0], uint32(len(fsNameBuf))); err != nil {
		return HostCheck{
			Category: "Host",
			Name:     "Storage volume filesystem",
			Status:   StatusWarn,
			Message:  fmt.Sprintf("Could not read volume info for %s: %v", windows.UTF16ToString(volBuf), err),
		}
	}

	volRoot := windows.UTF16ToString(volBuf)
	fsName := windows.UTF16ToString(fsNameBuf)
	if strings.EqualFold(fsName, "NTFS") {
		return HostCheck{
			Category: "Host",
			Name:     "Storage volume filesystem",
			Status:   StatusPass,
			Message:  fmt.Sprintf("%s is NTFS (required by containerd windows snapshotter)", volRoot),
		}
	}
	return HostCheck{
		Category: "Host",
		Name:     "Storage volume filesystem",
		Status:   StatusFail,
		Message:  fmt.Sprintf("%s uses %s; containerd's windows snapshotter requires NTFS", volRoot, fsName),
		Hint:     "Point storage.root in koma.toml to a directory on an NTFS volume.",
	}
}

func checkSystemContainerdPipe() HostCheck {
	const sysPipe = `\\.\pipe\containerd-containerd`
	_, err := os.Stat(sysPipe)
	if err == nil || errors.Is(err, os.ErrPermission) {
		return HostCheck{
			Category: "Host",
			Name:     "System containerd isolation",
			Status:   StatusInfo,
			Message:  fmt.Sprintf("System pipe %s is active (isolated from koma's user pipe)", sysPipe),
		}
	}
	return HostCheck{
		Category: "Host",
		Name:     "System containerd isolation",
		Status:   StatusInfo,
		Message:  fmt.Sprintf("System pipe %s is not active", sysPipe),
	}
}

func checkHCSService() HostCheck {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return HostCheck{
			Category: "Windows Runtime",
			Name:     "Host Compute Service (vmcompute)",
			Status:   StatusInfo,
			Message:  fmt.Sprintf("Unable to query SCM without elevation: %v", err),
		}
	}
	defer windows.CloseServiceHandle(scm)

	svcName, _ := windows.UTF16PtrFromString("vmcompute")
	svc, err := windows.OpenService(scm, svcName, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return HostCheck{
			Category: "Windows Runtime",
			Name:     "Host Compute Service (vmcompute)",
			Status:   StatusInfo,
			Message:  "vmcompute service not installed or inaccessible (needed only for running WCOW/Hyper-V containers)",
			Hint:     "Image pulls, content store, and metadata operations work without vmcompute; enable the Windows Containers feature if you plan to run WCOW containers.",
		}
	}
	defer windows.CloseServiceHandle(svc)

	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(svc, &st); err != nil {
		return HostCheck{
			Category: "Windows Runtime",
			Name:     "Host Compute Service (vmcompute)",
			Status:   StatusInfo,
			Message:  fmt.Sprintf("vmcompute found, status unreadable: %v", err),
		}
	}
	if st.CurrentState == windows.SERVICE_RUNNING {
		return HostCheck{
			Category: "Windows Runtime",
			Name:     "Host Compute Service (vmcompute)",
			Status:   StatusInfo,
			Message:  "vmcompute service is running",
		}
	}
	return HostCheck{
		Category: "Windows Runtime",
		Name:     "Host Compute Service (vmcompute)",
		Status:   StatusInfo,
		Message:  fmt.Sprintf("vmcompute service is installed (state=%d, not running)", st.CurrentState),
	}
}

func checkWindowsLayerPrivileges() HostCheck {
	hasBackup := tokenHasPrivilege("SeBackupPrivilege")
	hasRestore := tokenHasPrivilege("SeRestorePrivilege")
	if hasBackup && hasRestore {
		return HostCheck{
			Category: "Windows Runtime",
			Name:     "Windows layer privileges",
			Status:   StatusPass,
			Message:  "Token holds SeBackupPrivilege and SeRestorePrivilege",
		}
	}
	return HostCheck{
		Category: "Windows Runtime",
		Name:     "Windows layer privileges",
		Status:   StatusInfo,
		Message:  "Standard non-Admin token lacks SeBackupPrivilege/SeRestorePrivilege (expected on non-Admin Windows)",
		Hint:     "Daemon management, registry pulls, content/metadata ops work non-Admin; unpacking/committing WCOW layers or starting HCS containers may require elevated host privileges.",
	}
}

func tokenHasPrivilege(name string) bool {
	var luid windows.LUID
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	if err := windows.LookupPrivilegeValue(nil, namePtr, &luid); err != nil {
		return false
	}

	token := windows.GetCurrentProcessToken()
	var needed uint32
	_ = windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &needed)
	if needed == 0 {
		return false
	}
	buf := make([]byte, needed)
	if err := windows.GetTokenInformation(token, windows.TokenPrivileges, &buf[0], needed, &needed); err != nil {
		return false
	}

	tp := (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0]))
	privs := unsafe.Slice(&tp.Privileges[0], tp.PrivilegeCount)
	for _, p := range privs {
		if p.Luid == luid {
			return true
		}
	}
	return false
}
