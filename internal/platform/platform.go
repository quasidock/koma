package platform

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"
)

// Paths holds all koma-managed configuration, storage, binary, runtime, and log paths.
type Paths struct {
	ConfigDir       string `json:"config_dir"`
	DataDir         string `json:"data_dir"`
	BinDir          string `json:"bin_dir"`
	CNIBinDir       string `json:"cni_bin_dir"`
	CNIConfDir      string `json:"cni_conf_dir"`
	CertsDir        string `json:"certs_dir"`
	ConfDDir        string `json:"conf_d_dir"`
	ContainerdRoot  string `json:"containerd_root"`
	ContainerdState string `json:"containerd_state"`
	ContainerdTemp  string `json:"containerd_temp"`
	ContainerdOpt   string `json:"containerd_opt"`
	NerdctlDataRoot string `json:"nerdctl_data_root"`
	RunDir          string `json:"run_dir"`
	LogDir          string `json:"log_dir"`
	KomaConfig      string `json:"koma_config"`
	ContainerdCfg   string `json:"containerd_config"`
	NerdctlCfg      string `json:"nerdctl_config"`
	DaemonStateFile string `json:"daemon_state_file"`
	DaemonLogFile   string `json:"daemon_log_file"`
	ManifestFile    string `json:"manifest_file"`
}

// Endpoint describes the local containerd gRPC and TTRPC IPC endpoints.
type Endpoint struct {
	GRPC  string `json:"grpc"`
	TTRPC string `json:"ttrpc"`
}

// ProcessInfo captures live identity metadata for a process to prevent PID-reuse collisions.
type ProcessInfo struct {
	PID        int       `json:"pid"`
	Alive      bool      `json:"alive"`
	CreateTime time.Time `json:"create_time,omitempty"`
	ExePath    string    `json:"exe_path,omitempty"`
}

// CheckStatus classifies diagnostic results.
type CheckStatus string

const (
	StatusPass CheckStatus = "pass"
	StatusWarn CheckStatus = "warn"
	StatusFail CheckStatus = "fail"
	StatusInfo CheckStatus = "info"
)

// HostCheck represents a single platform-level diagnostic check.
type HostCheck struct {
	Category string      `json:"category"`
	Name     string      `json:"name"`
	Status   CheckStatus `json:"status"`
	Message  string      `json:"message"`
	Hint     string      `json:"hint,omitempty"`
}

// NewPaths constructs a consistent Paths layout from config and data root directories.
func NewPaths(configDir, dataDir string) Paths {
	configDir = filepath.Clean(configDir)
	dataDir = filepath.Clean(dataDir)
	binDir := filepath.Join(dataDir, "bin")
	runDir := filepath.Join(dataDir, "run")
	logDir := filepath.Join(dataDir, "logs")
	containerdDir := filepath.Join(dataDir, "containerd")

	return Paths{
		ConfigDir:       configDir,
		DataDir:         dataDir,
		BinDir:          binDir,
		CNIBinDir:       filepath.Join(binDir, "cni"),
		CNIConfDir:      filepath.Join(configDir, "cni", "conf"),
		CertsDir:        filepath.Join(configDir, "certs.d"),
		ConfDDir:        filepath.Join(configDir, "conf.d"),
		ContainerdRoot:  filepath.Join(containerdDir, "root"),
		ContainerdState: filepath.Join(containerdDir, "state"),
		ContainerdTemp:  filepath.Join(containerdDir, "temp"),
		ContainerdOpt:   filepath.Join(containerdDir, "opt"),
		NerdctlDataRoot: filepath.Join(dataDir, "nerdctl"),
		RunDir:          runDir,
		LogDir:          logDir,
		KomaConfig:      filepath.Join(configDir, "koma.toml"),
		ContainerdCfg:   filepath.Join(configDir, "containerd.toml"),
		NerdctlCfg:      filepath.Join(configDir, "nerdctl.toml"),
		DaemonStateFile: filepath.Join(runDir, "daemon.json"),
		DaemonLogFile:   filepath.Join(logDir, "containerd.log"),
		ManifestFile:    filepath.Join(binDir, "manifest.json"),
	}
}

// CurrentUsername returns the current OS username without any Windows DOMAIN\ prefix.
func CurrentUsername() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return stripDomainPrefix(u.Username)
	}
	for _, key := range []string{"USERNAME", "USER"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return stripDomainPrefix(v)
		}
	}
	return "user"
}

func stripDomainPrefix(name string) string {
	if idx := strings.LastIndex(name, `\`); idx >= 0 && idx+1 < len(name) {
		return name[idx+1:]
	}
	return name
}

// SanitizeIdentifier turns an arbitrary username into a safe lowercase identifier
// suitable for Windows named pipes and Unix socket paths.
func SanitizeIdentifier(s string) string {
	s = strings.ToLower(stripDomainPrefix(strings.TrimSpace(s)))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "user"
	}
	return out
}

// EnsureWritableDir creates path if missing (using normal user permissions so
// containerd's Windows MkdirAllWithACL hits its existing-dir fast path) and
// verifies the current user can create and delete files inside it.
func EnsureWritableDir(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("directory path must not be empty")
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("cannot create directory %q (access denied — if this path was previously created by containerd on Windows, MkdirAllWithACL may have locked out non-Admin access): %w", path, err)
		}
		return fmt.Errorf("create directory %q: %w", path, err)
	}

	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("cannot access directory %q (access denied — directory ACL likely restricts access to Administrators/SYSTEM): %w", path, err)
		}
		return fmt.Errorf("stat directory %q: %w", path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("path %q exists but is not a directory", path)
	}

	probe := filepath.Join(path, fmt.Sprintf(".koma-probe-%d-%d", os.Getpid(), time.Now().UnixNano()))
	f, err := os.OpenFile(probe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("directory %q is not writable by the current user (access denied — on Windows this typically happens if containerd created it via MkdirAllWithACL with Admins/SYSTEM-only permissions; remove it as Admin or point koma to a fresh directory): %w", path, err)
		}
		return fmt.Errorf("write probe failed in %q: %w", path, err)
	}
	_ = f.Close()
	if err := os.Remove(probe); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cleanup probe file %q: %w", probe, err)
	}
	return nil
}
