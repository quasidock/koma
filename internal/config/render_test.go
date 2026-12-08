package config

import (
	"path/filepath"
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/quasidock/koma/internal/platform"
)

func TestDetectContainerdConfigVersion(t *testing.T) {
	tests := []struct {
		ver  string
		want int
	}{
		{"2.4.2", 4},
		{"v2.4.0", 4},
		{"2.5.1-rc.1", 4},
		{"3.0.0", 4},
		{"2.3.9", 3},
		{"2.0.0", 3},
		{"1.7.25", 2},
		{"", 4},
		{"unknown", 4},
	}
	for _, tc := range tests {
		if got := DetectContainerdConfigVersion(tc.ver); got != tc.want {
			t.Errorf("DetectContainerdConfigVersion(%q) = %d, want %d", tc.ver, got, tc.want)
		}
	}
}

func TestRenderContainerdTOMLSchemas(t *testing.T) {
	tmp := t.TempDir()
	paths := platform.NewPaths(filepath.Join(tmp, "cfg"), filepath.Join(tmp, "data"))
	ep := platform.Endpoint{
		GRPC:  `\\.\pipe\koma-containerd-test`,
		TTRPC: `\\.\pipe\koma-containerd-test.ttrpc`,
	}
	cfg := Default(paths, ep)

	for _, schema := range []int{2, 3, 4} {
		data, err := RenderContainerdTOML(cfg, schema)
		if err != nil {
			t.Fatalf("RenderContainerdTOML(v%d): %v", schema, err)
		}

		var parsed map[string]any
		if err := toml.Unmarshal(data, &parsed); err != nil {
			t.Fatalf("Unmarshal v%d TOML failed: %v\n%s", schema, err, string(data))
		}
		if gotVer, ok := parsed["version"].(int64); !ok || int(gotVer) != schema {
			t.Errorf("v%d: parsed version = %v, want %d", schema, parsed["version"], schema)
		}
		if parsed["root"] != cfg.Storage.Root {
			t.Errorf("v%d: root = %v, want %s", schema, parsed["root"], cfg.Storage.Root)
		}
		if parsed["state"] != cfg.Storage.State {
			t.Errorf("v%d: state = %v, want %s", schema, parsed["state"], cfg.Storage.State)
		}

		if schema == 4 {
			plugins := parsed["plugins"].(map[string]any)
			grpcCfg := plugins["io.containerd.server.v1.grpc"].(map[string]any)
			ttrpcCfg := plugins["io.containerd.server.v1.ttrpc"].(map[string]any)
			if grpcCfg["address"] != ep.GRPC {
				t.Errorf("v4 grpc address = %v, want %s", grpcCfg["address"], ep.GRPC)
			}
			if ttrpcCfg["address"] != ep.TTRPC {
				t.Errorf("v4 ttrpc address = %v, want %s", ttrpcCfg["address"], ep.TTRPC)
			}
			if _, hasTopGRPC := parsed["grpc"]; hasTopGRPC {
				t.Errorf("v4 should not emit top-level [grpc]")
			}
		} else {
			grpcCfg := parsed["grpc"].(map[string]any)
			ttrpcCfg := parsed["ttrpc"].(map[string]any)
			if grpcCfg["address"] != ep.GRPC {
				t.Errorf("v%d grpc address = %v, want %s", schema, grpcCfg["address"], ep.GRPC)
			}
			if ttrpcCfg["address"] != ep.TTRPC {
				t.Errorf("v%d ttrpc address = %v, want %s", schema, ttrpcCfg["address"], ep.TTRPC)
			}
		}
	}
}

func TestRenderContainerdTOMLWithCRIEnabled(t *testing.T) {
	tmp := t.TempDir()
	paths := platform.NewPaths(filepath.Join(tmp, "cfg"), filepath.Join(tmp, "data"))
	cfg := Default(paths, platform.Endpoint{
		GRPC:  `\\.\pipe\koma-cri`,
		TTRPC: `\\.\pipe\koma-cri.ttrpc`,
	})
	cfg.Daemon.EnableCRI = true

	data, err := RenderContainerdTOML(cfg, 4)
	if err != nil {
		t.Fatalf("RenderContainerdTOML: %v", err)
	}
	if strings.Contains(string(data), "io.containerd.grpc.v1.cri") {
		t.Errorf("expected CRI not to be disabled when EnableCRI=true:\n%s", string(data))
	}
	if !strings.Contains(string(data), "io.containerd.cri.v1.runtime") {
		t.Errorf("expected CRI runtime CNI section when EnableCRI=true:\n%s", string(data))
	}

	cfg.Daemon.DisableCimFS = true
	dataCimOff, err := RenderContainerdTOML(cfg, 4)
	if err != nil {
		t.Fatalf("RenderContainerdTOML with DisableCimFS: %v", err)
	}
	if !strings.Contains(string(dataCimOff), "io.containerd.snapshotter.v1.cimfs") {
		t.Errorf("expected cimfs in disabled_plugins when DisableCimFS=true:\n%s", string(dataCimOff))
	}
}

func TestRenderNerdctlTOMLAndSaveLoadRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	paths := platform.NewPaths(filepath.Join(tmp, "cfg"), filepath.Join(tmp, "data"))
	ep := platform.Endpoint{
		GRPC:  `\\.\pipe\koma-roundtrip`,
		TTRPC: `\\.\pipe\koma-roundtrip.ttrpc`,
	}
	cfg := Default(paths, ep)
	cfg.Client.Namespace = "koma-dev"

	if err := Save(paths.KomaConfig, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(paths.KomaConfig, paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Client.Namespace != "koma-dev" || loaded.Daemon.GRPCAddress != ep.GRPC {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}

	nerdBytes, err := RenderNerdctlTOML(loaded)
	if err != nil {
		t.Fatalf("RenderNerdctlTOML: %v", err)
	}
	var parsed nerdctlTOML
	if err := toml.Unmarshal(nerdBytes, &parsed); err != nil {
		t.Fatalf("unmarshal nerdctl.toml: %v\n%s", err, string(nerdBytes))
	}
	if parsed.Address != ep.GRPC || parsed.Namespace != "koma-dev" || parsed.DataRoot != paths.NerdctlDataRoot {
		t.Errorf("unexpected nerdctl.toml parsed values: %+v", parsed)
	}
}

func TestValidateErrors(t *testing.T) {
	tmp := t.TempDir()
	paths := platform.NewPaths(filepath.Join(tmp, "cfg"), filepath.Join(tmp, "data"))
	cfg := Default(paths, platform.Endpoint{GRPC: "a", TTRPC: "b"})

	bad := *cfg
	bad.Storage.State = bad.Storage.Root
	if err := bad.Validate(); err == nil {
		t.Errorf("expected error when root == state")
	}

	bad = *cfg
	bad.Daemon.TTRPCAddress = bad.Daemon.GRPCAddress
	if err := bad.Validate(); err == nil {
		t.Errorf("expected error when grpc == ttrpc")
	}

	bad = *cfg
	bad.Daemon.LogLevel = "verbose"
	if err := bad.Validate(); err == nil {
		t.Errorf("expected error for invalid log level")
	}
}
