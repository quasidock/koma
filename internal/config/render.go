package config

import (
	"bytes"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/quasidock/koma/internal/platform"
)

// RenderContainerdTOML renders a non-Admin containerd config matching the
// target containerd schema version (2, 3, or 4).
func RenderContainerdTOML(cfg *KomaConfig, schemaVersion int) ([]byte, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if schemaVersion < 2 || schemaVersion > 4 {
		schemaVersion = 4
	}

	disabled := buildDisabledPlugins(cfg, schemaVersion)
	pluginsMap := map[string]any{}

	if cfg.Storage.Opt != "" {
		pluginsMap["io.containerd.internal.v1.opt"] = map[string]any{
			"path": cfg.Storage.Opt,
		}
		if schemaVersion >= 3 {
			pluginsMap["io.containerd.image-verifier.v1.bindir"] = map[string]any{
				"bin_dir": filepath.Join(cfg.Storage.Opt, "image-verifier", "bin"),
			}
		}
	}

	if cfg.Daemon.DisableNRI && schemaVersion >= 3 {
		pluginsMap["io.containerd.nri.v1.nri"] = map[string]any{
			"disable": true,
		}
	}

	if cfg.Daemon.EnableCRI {
		cniConf := map[string]any{
			"conf_dir": cfg.Storage.CNIConfDir,
		}
		if schemaVersion >= 3 {
			cniConf["bin_dirs"] = []string{cfg.Storage.CNIBinDir}
			pluginsMap["io.containerd.cri.v1.runtime"] = map[string]any{
				"cni": cniConf,
			}
		} else {
			cniConf["bin_dir"] = cfg.Storage.CNIBinDir
			pluginsMap["io.containerd.grpc.v1.cri"] = map[string]any{
				"cni": cniConf,
			}
		}
	}

	doc := map[string]any{
		"version":          schemaVersion,
		"root":             cfg.Storage.Root,
		"state":            cfg.Storage.State,
		"disabled_plugins": disabled,
		"debug": map[string]any{
			"level": cfg.Daemon.LogLevel,
		},
	}

	if cfg.Storage.Temp != "" {
		doc["temp"] = cfg.Storage.Temp
	}
	if cfg.Storage.ConfDDir != "" {
		doc["imports"] = []string{filepath.Join(cfg.Storage.ConfDDir, "*.toml")}
	}

	if schemaVersion >= 4 {
		grpcSection := map[string]any{
			"address": cfg.Daemon.GRPCAddress,
		}
		ttrpcSection := map[string]any{
			"address": cfg.Daemon.TTRPCAddress,
		}
		if runtime.GOOS == "windows" {
			grpcSection["uid"] = -1
			grpcSection["gid"] = -1
			ttrpcSection["uid"] = -1
			ttrpcSection["gid"] = -1
		}
		pluginsMap["io.containerd.server.v1.grpc"] = grpcSection
		pluginsMap["io.containerd.server.v1.ttrpc"] = ttrpcSection
	} else {
		grpcSection := map[string]any{
			"address": cfg.Daemon.GRPCAddress,
		}
		ttrpcSection := map[string]any{
			"address": cfg.Daemon.TTRPCAddress,
		}
		if runtime.GOOS == "windows" {
			grpcSection["uid"] = -1
			grpcSection["gid"] = -1
			ttrpcSection["uid"] = -1
			ttrpcSection["gid"] = -1
		}
		doc["grpc"] = grpcSection
		doc["ttrpc"] = ttrpcSection
	}

	if len(pluginsMap) > 0 {
		doc["plugins"] = pluginsMap
	}

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# Managed by koma (containerd config schema version = %d).\n", schemaVersion)
	buf.WriteString("# Do not edit directly; modify koma.toml or place drop-in overrides in conf.d/.\n\n")
	if err := toml.NewEncoder(&buf).Encode(doc); err != nil {
		return nil, fmt.Errorf("encode containerd.toml: %w", err)
	}
	return buf.Bytes(), nil
}

func buildDisabledPlugins(cfg *KomaConfig, schemaVersion int) []string {
	var disabled []string
	if !cfg.Daemon.EnableCRI {
		if schemaVersion >= 3 {
			disabled = append(disabled,
				"io.containerd.grpc.v1.cri",
				"io.containerd.cri.v1.runtime",
				"io.containerd.cri.v1.images",
			)
		} else {
			disabled = append(disabled, "io.containerd.grpc.v1.cri")
		}
	}
	// On Windows without Admin, the cimfs snapshotter attempts to create and
	// format a base scratch VHD on startup, which fails with privilege errors
	// and cascades to break io.containerd.metadata.v1.bolt and all core services.
	if cfg.Daemon.DisableCimFS && schemaVersion >= 3 {
		disabled = append(disabled,
			"io.containerd.snapshotter.v1.cimfs",
			"io.containerd.snapshotter.v1.blockcim",
		)
	}
	for _, p := range cfg.Daemon.ExtraDisabledPlugins {
		p = strings.TrimSpace(p)
		if p != "" && !slices.Contains(disabled, p) {
			disabled = append(disabled, p)
		}
	}
	if disabled == nil {
		return []string{}
	}
	return disabled
}

type nerdctlTOML struct {
	Address          string   `toml:"address"`
	Namespace        string   `toml:"namespace"`
	Snapshotter      string   `toml:"snapshotter,omitempty"`
	DataRoot         string   `toml:"data_root"`
	CNIPath          string   `toml:"cni_path,omitempty"`
	CNINetConfPath   string   `toml:"cni_netconfpath,omitempty"`
	HostsDir         []string `toml:"hosts_dir,omitempty"`
	InsecureRegistry bool     `toml:"insecure_registry"`
}

// RenderNerdctlTOML renders koma's isolated nerdctl.toml referenced via $NERDCTL_TOML.
func RenderNerdctlTOML(cfg *KomaConfig) ([]byte, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	doc := nerdctlTOML{
		Address:          cfg.Daemon.GRPCAddress,
		Namespace:        cfg.Client.Namespace,
		Snapshotter:      cfg.Client.Snapshotter,
		DataRoot:         cfg.Storage.NerdctlDataRoot,
		CNIPath:          cfg.Storage.CNIBinDir,
		CNINetConfPath:   cfg.Storage.CNIConfDir,
		InsecureRegistry: cfg.Client.InsecureRegistry,
	}
	if cfg.Storage.CertsDir != "" {
		doc.HostsDir = []string{cfg.Storage.CertsDir}
	}

	var buf bytes.Buffer
	buf.WriteString("# Managed by koma — referenced automatically via NERDCTL_TOML.\n")
	buf.WriteString("# Edit koma.toml and run `koma config render` to regenerate.\n\n")
	if err := toml.NewEncoder(&buf).Encode(doc); err != nil {
		return nil, fmt.Errorf("encode nerdctl.toml: %w", err)
	}
	return buf.Bytes(), nil
}

// ManagedDirectories returns all directories that koma must pre-create and
// keep user-writable (in particular root, state, and temp to defeat Windows
// containerd's MkdirAllWithACL lockout).
func ManagedDirectories(paths platform.Paths, cfg *KomaConfig) []string {
	dirs := []string{
		paths.ConfigDir,
		paths.DataDir,
		paths.BinDir,
		paths.RunDir,
		paths.LogDir,
		cfg.Storage.Root,
		cfg.Storage.State,
		cfg.Storage.Temp,
		cfg.Storage.Opt,
		filepath.Join(cfg.Storage.Opt, "bin"),
		filepath.Join(cfg.Storage.Opt, "lib"),
		filepath.Join(cfg.Storage.Opt, "image-verifier", "bin"),
		cfg.Storage.NerdctlDataRoot,
		cfg.Storage.CNIBinDir,
		cfg.Storage.CNIConfDir,
		cfg.Storage.CertsDir,
		cfg.Storage.ConfDDir,
	}
	var out []string
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d != "" {
			out = append(out, d)
		}
	}
	return out
}

// EnsureDirectories creates and write-probes every koma-managed directory.
func EnsureDirectories(paths platform.Paths, cfg *KomaConfig) error {
	for _, d := range ManagedDirectories(paths, cfg) {
		if err := platform.EnsureWritableDir(d); err != nil {
			return err
		}
	}
	return nil
}

// WriteRenderedConfigs generates and atomically writes containerd.toml and nerdctl.toml.
func WriteRenderedConfigs(paths platform.Paths, cfg *KomaConfig, schemaVersion int) error {
	ctdBytes, err := RenderContainerdTOML(cfg, schemaVersion)
	if err != nil {
		return err
	}
	nerdBytes, err := RenderNerdctlTOML(cfg)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(paths.ContainerdCfg, ctdBytes, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", paths.ContainerdCfg, err)
	}
	if err := writeFileAtomic(paths.NerdctlCfg, nerdBytes, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", paths.NerdctlCfg, err)
	}
	return nil
}
