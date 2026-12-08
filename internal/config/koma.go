package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/quasidock/koma/internal/binaries"
	"github.com/quasidock/koma/internal/platform"
)

const CurrentKomaConfigVersion = 1

var validLogLevels = []string{"trace", "debug", "info", "warn", "error", "fatal", "panic"}

// KomaConfig is the user-editable source of truth stored in koma.toml.
type KomaConfig struct {
	Version  int            `toml:"version" json:"version"`
	Daemon   DaemonConfig   `toml:"daemon" json:"daemon"`
	Storage  StorageConfig  `toml:"storage" json:"storage"`
	Client   ClientConfig   `toml:"client" json:"client"`
	Binaries BinariesConfig `toml:"binaries" json:"binaries"`
}

// DaemonConfig controls how koma configures and supervises containerd.
type DaemonConfig struct {
	GRPCAddress          string   `toml:"grpc_address" json:"grpc_address"`
	TTRPCAddress         string   `toml:"ttrpc_address" json:"ttrpc_address"`
	LogLevel             string   `toml:"log_level" json:"log_level"`
	AutoStart            bool     `toml:"auto_start" json:"auto_start"`
	StartTimeout         string   `toml:"start_timeout" json:"start_timeout"`
	StopTimeout          string   `toml:"stop_timeout" json:"stop_timeout"`
	EnableCRI            bool     `toml:"enable_cri" json:"enable_cri"`
	DisableNRI           bool     `toml:"disable_nri" json:"disable_nri"`
	DisableCimFS         bool     `toml:"disable_cimfs" json:"disable_cimfs"`
	ConfigVersion        int      `toml:"config_version,omitempty" json:"config_version,omitempty"`
	ExtraDisabledPlugins []string `toml:"extra_disabled_plugins" json:"extra_disabled_plugins"`
}

// StorageConfig holds all user-owned storage and plugin directories.
type StorageConfig struct {
	Root            string `toml:"root" json:"root"`
	State           string `toml:"state" json:"state"`
	Temp            string `toml:"temp" json:"temp"`
	Opt             string `toml:"opt" json:"opt"`
	NerdctlDataRoot string `toml:"nerdctl_data_root" json:"nerdctl_data_root"`
	CNIBinDir       string `toml:"cni_bin_dir" json:"cni_bin_dir"`
	CNIConfDir      string `toml:"cni_conf_dir" json:"cni_conf_dir"`
	CertsDir        string `toml:"certs_dir" json:"certs_dir"`
	ConfDDir        string `toml:"conf_d_dir" json:"conf_d_dir"`
}

// ClientConfig holds default client settings for ctr and nerdctl.
type ClientConfig struct {
	Namespace        string `toml:"namespace" json:"namespace"`
	Snapshotter      string `toml:"snapshotter" json:"snapshotter"`
	InsecureRegistry bool   `toml:"insecure_registry" json:"insecure_registry"`
}

// BinariesConfig holds optional explicit overrides for stack executables.
type BinariesConfig struct {
	Containerd string `toml:"containerd" json:"containerd"`
	Ctr        string `toml:"ctr" json:"ctr"`
	Nerdctl    string `toml:"nerdctl" json:"nerdctl"`
	RunhcsShim string `toml:"runhcs_shim,omitempty" json:"runhcs_shim,omitempty"`
}

// Default builds a complete default KomaConfig from platform paths and endpoint.
func Default(paths platform.Paths, ep platform.Endpoint) *KomaConfig {
	return &KomaConfig{
		Version: CurrentKomaConfigVersion,
		Daemon: DaemonConfig{
			GRPCAddress:          ep.GRPC,
			TTRPCAddress:         ep.TTRPC,
			LogLevel:             "info",
			AutoStart:            true,
			StartTimeout:         "15s",
			StopTimeout:          "10s",
			EnableCRI:            false,
			DisableNRI:           true,
			DisableCimFS:         platform.DefaultSnapshotter() == "windows",
			ExtraDisabledPlugins: []string{},
		},
		Storage: StorageConfig{
			Root:            paths.ContainerdRoot,
			State:           paths.ContainerdState,
			Temp:            paths.ContainerdTemp,
			Opt:             paths.ContainerdOpt,
			NerdctlDataRoot: paths.NerdctlDataRoot,
			CNIBinDir:       paths.CNIBinDir,
			CNIConfDir:      paths.CNIConfDir,
			CertsDir:        paths.CertsDir,
			ConfDDir:        paths.ConfDDir,
		},
		Client: ClientConfig{
			Namespace:        "default",
			Snapshotter:      platform.DefaultSnapshotter(),
			InsecureRegistry: false,
		},
		Binaries: BinariesConfig{},
	}
}

// Load reads koma.toml from path, overlaying it on top of defaults derived from paths.
func Load(path string, paths platform.Paths) (*KomaConfig, error) {
	ep := platform.DefaultEndpoint(platform.CurrentUsername())
	cfg := Default(paths, ep)

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := toml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if cfg.Daemon.ExtraDisabledPlugins == nil {
		cfg.Daemon.ExtraDisabledPlugins = []string{}
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return cfg, nil
}

// Save marshals cfg to path atomically with a descriptive header.
func Save(path string, cfg *KomaConfig) error {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("validate config: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}

	var buf bytes.Buffer
	buf.WriteString("# koma configuration — edit this file and run `koma config render` (or `koma daemon restart`)\n")
	buf.WriteString("# Drop-in containerd TOML overrides can also be placed under storage.conf_d_dir.\n\n")
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(cfg); err != nil {
		return fmt.Errorf("encode koma.toml: %w", err)
	}
	return writeFileAtomic(path, buf.Bytes(), 0o600)
}

// Validate checks cfg invariants so misconfigurations fail early and clearly.
func (c *KomaConfig) Validate() error {
	if c == nil {
		return errors.New("config is nil")
	}
	if c.Version <= 0 {
		c.Version = CurrentKomaConfigVersion
	}
	if strings.TrimSpace(c.Daemon.GRPCAddress) == "" {
		return errors.New("daemon.grpc_address must not be empty")
	}
	if strings.TrimSpace(c.Daemon.TTRPCAddress) == "" {
		return errors.New("daemon.ttrpc_address must not be empty")
	}
	if strings.EqualFold(strings.TrimSpace(c.Daemon.GRPCAddress), strings.TrimSpace(c.Daemon.TTRPCAddress)) {
		return errors.New("daemon.grpc_address and daemon.ttrpc_address must be different")
	}
	if c.Daemon.LogLevel != "" && !slices.Contains(validLogLevels, strings.ToLower(c.Daemon.LogLevel)) {
		return fmt.Errorf("daemon.log_level %q is invalid (expected one of: %s)", c.Daemon.LogLevel, strings.Join(validLogLevels, ", "))
	}
	if c.Daemon.ConfigVersion != 0 && (c.Daemon.ConfigVersion < 2 || c.Daemon.ConfigVersion > 4) {
		return fmt.Errorf("daemon.config_version must be 0 (auto), 2, 3, or 4 (got %d)", c.Daemon.ConfigVersion)
	}
	if _, err := time.ParseDuration(c.Daemon.StartTimeout); err != nil {
		return fmt.Errorf("daemon.start_timeout %q: %w", c.Daemon.StartTimeout, err)
	}
	if _, err := time.ParseDuration(c.Daemon.StopTimeout); err != nil {
		return fmt.Errorf("daemon.stop_timeout %q: %w", c.Daemon.StopTimeout, err)
	}
	if strings.TrimSpace(c.Storage.Root) == "" {
		return errors.New("storage.root must not be empty")
	}
	if strings.TrimSpace(c.Storage.State) == "" {
		return errors.New("storage.state must not be empty")
	}
	if strings.EqualFold(filepath.Clean(c.Storage.Root), filepath.Clean(c.Storage.State)) {
		return errors.New("storage.root and storage.state must be different paths")
	}
	if strings.TrimSpace(c.Client.Namespace) == "" {
		return errors.New("client.namespace must not be empty")
	}
	return nil
}

// StartTimeoutDuration returns the parsed daemon startup wait timeout.
func (c *KomaConfig) StartTimeoutDuration() time.Duration {
	if d, err := time.ParseDuration(c.Daemon.StartTimeout); err == nil && d > 0 {
		return d
	}
	return 15 * time.Second
}

// StopTimeoutDuration returns the parsed graceful daemon stop timeout.
func (c *KomaConfig) StopTimeoutDuration() time.Duration {
	if d, err := time.ParseDuration(c.Daemon.StopTimeout); err == nil && d > 0 {
		return d
	}
	return 10 * time.Second
}

// BinaryOverrides converts BinariesConfig to binaries.Overrides.
func (c *KomaConfig) BinaryOverrides() binaries.Overrides {
	return binaries.Overrides{
		Containerd: c.Binaries.Containerd,
		Ctr:        c.Binaries.Ctr,
		Nerdctl:    c.Binaries.Nerdctl,
		RunhcsShim: c.Binaries.RunhcsShim,
	}
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".koma-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		// On Windows chmod only manages read-only bit; ignore unsupported errors.
		_ = err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
