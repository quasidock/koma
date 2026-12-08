package daemon

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quasidock/koma/internal/config"
	"github.com/quasidock/koma/internal/platform"
)

func TestMatchesProcess(t *testing.T) {
	now := time.Now().UTC()
	st := &State{
		PID:        1234,
		CreateTime: now,
		ExePath:    `C:\Users\Test\AppData\Local\koma\bin\containerd.exe`,
	}

	if !MatchesProcess(st, platform.ProcessInfo{
		PID:        1234,
		Alive:      true,
		CreateTime: now.Add(200 * time.Millisecond),
		ExePath:    `C:\Users\Test\AppData\Local\koma\bin\CONTAINERD.EXE`,
	}) {
		t.Errorf("expected exact process match")
	}

	// PID reused by a different process with later start time.
	if MatchesProcess(st, platform.ProcessInfo{
		PID:        1234,
		Alive:      true,
		CreateTime: now.Add(10 * time.Second),
		ExePath:    `C:\Windows\System32\notepad.exe`,
	}) {
		t.Errorf("expected mismatch when CreateTime and ExePath differ")
	}

	// Process belongs to another security context (empty metadata on live probe).
	if MatchesProcess(st, platform.ProcessInfo{
		PID:   1234,
		Alive: true,
	}) {
		t.Errorf("expected mismatch when CreateTime missing on live probe")
	}

	// Dead process.
	if MatchesProcess(st, platform.ProcessInfo{PID: 1234, Alive: false}) {
		t.Errorf("expected mismatch when Alive=false")
	}
}

func TestRotateAndTailLogs(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "containerd.log")
	if err := os.WriteFile(logPath, []byte("line1\nline2\nline3\nline4\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	lines, err := ReadTailLines(logPath, 2)
	if err != nil {
		t.Fatalf("ReadTailLines: %v", err)
	}
	if len(lines) != 2 || lines[0] != "line3" || lines[1] != "line4" {
		t.Fatalf("unexpected tail lines: %#v", lines)
	}

	// Test follow mode picks up appended content and exits cleanly on cancel.
	ctx, cancel := context.WithCancel(context.Background())
	var buf bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- TailFile(ctx, logPath, 1, true, &buf)
	}()

	time.Sleep(150 * time.Millisecond)
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("line5\n")
	_ = f.Close()

	time.Sleep(350 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("TailFile follow error: %v", err)
	}
	if !strings.Contains(buf.String(), "line4") || !strings.Contains(buf.String(), "line5") {
		t.Errorf("expected line4 and line5 in follow output, got %q", buf.String())
	}

	// Test rotation.
	if err := RotateIfNeeded(logPath, 5); err != nil {
		t.Fatalf("RotateIfNeeded: %v", err)
	}
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Errorf("expected rotated backup file %s.1: %v", logPath, err)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Errorf("expected original log file moved after rotation")
	}
}

func TestStatusDetectsStalePID(t *testing.T) {
	tmp := t.TempDir()
	paths := platform.NewPaths(filepath.Join(tmp, "cfg"), filepath.Join(tmp, "data"))
	cfg := config.Default(paths, platform.Endpoint{
		GRPC:  `\\.\pipe\koma-nonexistent-test-pipe`,
		TTRPC: `\\.\pipe\koma-nonexistent-test-pipe.ttrpc`,
	})

	stale := &State{
		PID:          999999,
		CreateTime:   time.Now().Add(-time.Hour).UTC(),
		ExePath:      `C:\fake\containerd.exe`,
		GRPCAddress:  cfg.Daemon.GRPCAddress,
		TTRPCAddress: cfg.Daemon.TTRPCAddress,
		ConfigPath:   paths.ContainerdCfg,
		LogPath:      paths.DaemonLogFile,
		StartedAt:    time.Now().Add(-time.Hour).UTC(),
	}
	if err := SaveState(paths.DaemonStateFile, stale); err != nil {
		t.Fatalf("SaveState: %v", err)
	}

	mgr := NewManager(paths, cfg)
	st, err := mgr.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Running {
		t.Errorf("expected Running=false for stale PID")
	}
	if !st.StalePID {
		t.Errorf("expected StalePID=true for stale PID")
	}
	if st.Reachable {
		t.Errorf("expected Reachable=false for nonexistent pipe")
	}
}
