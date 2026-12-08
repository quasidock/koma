package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quasidock/koma/internal/config"
	"github.com/quasidock/koma/internal/platform"
)

func TestReportSummaryAndFormatting(t *testing.T) {
	rep := &Report{}
	rep.add(platform.HostCheck{Category: "Host", Name: "OS", Status: platform.StatusPass, Message: "ok"})
	rep.add(platform.HostCheck{Category: "Config", Name: "koma.toml", Status: platform.StatusWarn, Message: "missing", Hint: "run koma init"})
	rep.add(platform.HostCheck{Category: "Daemon", Name: "status", Status: platform.StatusInfo, Message: "stopped"})

	if rep.HasFailures() {
		t.Errorf("expected HasFailures=false when only pass/warn/info")
	}

	rep.add(platform.HostCheck{Category: "Storage", Name: "root", Status: platform.StatusFail, Message: "locked"})
	if !rep.HasFailures() {
		t.Errorf("expected HasFailures=true when a FAIL check exists")
	}

	var buf bytes.Buffer
	FormatTable(rep, &buf)
	out := buf.String()
	for _, want := range []string{"== Host ==", "[PASS]", "[WARN]", "[FAIL]", "[INFO]", "Hint: run koma init", "Summary: 1 passed, 1 warnings, 1 failed, 1 info"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in formatted table:\n%s", want, out)
		}
	}

	// Verify clean JSON serialization.
	if _, err := json.Marshal(rep); err != nil {
		t.Fatalf("json.Marshal(rep): %v", err)
	}
}

func TestDoctorRunInitializedWorkspace(t *testing.T) {
	tmp := t.TempDir()
	paths := platform.NewPaths(filepath.Join(tmp, "cfg"), filepath.Join(tmp, "data"))
	cfg := config.Default(paths, platform.Endpoint{
		GRPC:  `\\.\pipe\koma-doctor-test`,
		TTRPC: `\\.\pipe\koma-doctor-test.ttrpc`,
	})
	if err := config.EnsureDirectories(paths, cfg); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	if err := config.Save(paths.KomaConfig, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := config.WriteRenderedConfigs(paths, cfg, 4); err != nil {
		t.Fatalf("WriteRenderedConfigs: %v", err)
	}

	rep := Run(context.Background(), paths, paths.KomaConfig)
	if len(rep.Checks) == 0 {
		t.Fatalf("expected non-empty doctor checks")
	}

	foundValidKoma := false
	foundWritableRoot := false
	for _, c := range rep.Checks {
		if c.Name == "koma.toml" && c.Status == platform.StatusPass {
			foundValidKoma = true
		}
		if c.Name == "containerd root" && c.Status == platform.StatusPass {
			foundWritableRoot = true
		}
	}
	if !foundValidKoma {
		t.Errorf("expected koma.toml PASS check in report")
	}
	if !foundWritableRoot {
		t.Errorf("expected containerd root PASS check in report")
	}
}
