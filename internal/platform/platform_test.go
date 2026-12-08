package platform

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSanitizeIdentifier(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{`DESKTOP-ABC\Test`, "test"},
		{`CORP\Jane.Doe`, "jane-doe"},
		{"  Alice_123  ", "alice-123"},
		{"---", "user"},
		{"", "user"},
	}
	for _, tc := range tests {
		if got := SanitizeIdentifier(tc.in); got != tc.want {
			t.Errorf("SanitizeIdentifier(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDefaultPathsWithKomaHome(t *testing.T) {
	tmp := t.TempDir()
	paths, err := DefaultPaths(tmp)
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	if !strings.HasPrefix(paths.KomaConfig, tmp) {
		t.Errorf("KomaConfig %q not under %q", paths.KomaConfig, tmp)
	}
	if !strings.HasPrefix(paths.ContainerdRoot, tmp) {
		t.Errorf("ContainerdRoot %q not under %q", paths.ContainerdRoot, tmp)
	}
	if paths.ContainerdRoot == paths.ContainerdState {
		t.Errorf("ContainerdRoot and ContainerdState must differ")
	}
}

func TestEnsureWritableDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "root")
	if err := EnsureWritableDir(dir); err != nil {
		t.Fatalf("EnsureWritableDir failed: %v", err)
	}
	// Calling again on an existing directory must succeed cleanly.
	if err := EnsureWritableDir(dir); err != nil {
		t.Fatalf("second EnsureWritableDir failed: %v", err)
	}
	// Probe file must be cleaned up.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected empty directory after probe cleanup, found %d entries", len(entries))
	}
}

// TestHelperDetachedProcess acts as both a child daemon stub and a CTRL_BREAK
// signal sender during TestDetachedLifecycleGracefulStop.
func TestHelperDetachedProcess(t *testing.T) {
	mode := os.Getenv("KOMA_TEST_HELPER_MODE")
	switch mode {
	case "child":
		readyFile := os.Getenv("KOMA_TEST_READY_FILE")
		stoppedFile := os.Getenv("KOMA_TEST_STOPPED_FILE")
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt)
		_ = os.WriteFile(readyFile, []byte("ready"), 0o600)
		select {
		case <-sigCh:
			_ = os.WriteFile(stoppedFile, []byte("graceful"), 0o600)
			os.Exit(0)
		case <-time.After(15 * time.Second):
			os.Exit(2)
		}
	case "signal":
		// Invoked with: <testbin> __signal-break <pid>
		for i, a := range os.Args {
			if a == "__signal-break" && i+1 < len(os.Args) {
				pid, err := strconv.Atoi(os.Args[i+1])
				if err != nil {
					os.Exit(3)
				}
				if err := SendCtrlBreak(pid); err != nil {
					_, _ = os.Stderr.WriteString(err.Error())
					os.Exit(4)
				}
				os.Exit(0)
			}
		}
	}
}

func TestDetachedLifecycleGracefulStop(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific CTRL_BREAK_EVENT helper test")
	}

	tmp := t.TempDir()
	readyFile := filepath.Join(tmp, "ready")
	stoppedFile := filepath.Join(tmp, "stopped")

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	child := exec.Command(self, "-test.run=^TestHelperDetachedProcess$")
	child.Env = append(os.Environ(),
		"KOMA_TEST_HELPER_MODE=child",
		"KOMA_TEST_READY_FILE="+readyFile,
		"KOMA_TEST_STOPPED_FILE="+stoppedFile,
	)
	ConfigureDetached(child)
	if err := child.Start(); err != nil {
		t.Fatalf("start detached child: %v", err)
	}
	pid := child.Process.Pid
	t.Cleanup(func() {
		_ = ForceKill(pid)
	})

	// Wait for child to register signal handler.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(readyFile); err != nil {
		t.Fatalf("child never became ready")
	}

	info, err := InspectProcess(pid)
	if err != nil {
		t.Fatalf("InspectProcess: %v", err)
	}
	if !info.Alive || info.CreateTime.IsZero() || info.ExePath == "" {
		t.Fatalf("unexpected ProcessInfo: %+v", info)
	}

	// Send CTRL_BREAK_EVENT via detached helper invoking TestHelperDetachedProcess.
	helperCmd := exec.Command(self, "-test.run=^TestHelperDetachedProcess$", "__signal-break", strconv.Itoa(pid))
	helperCmd.Env = append(os.Environ(), "KOMA_TEST_HELPER_MODE=signal")
	helperCmd.SysProcAttr = detachedHelperSysProcAttr()
	if out, err := helperCmd.CombinedOutput(); err != nil {
		t.Fatalf("signal helper failed: %v (output=%s)", err, string(out))
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- child.Wait()
	}()
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("child exited with error instead of clean interrupt: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for child graceful shutdown")
	}

	got, err := os.ReadFile(stoppedFile)
	if err != nil || string(got) != "graceful" {
		t.Fatalf("expected graceful stop marker, got %q (err=%v)", string(got), err)
	}

	// Verify InspectProcess reports dead after exit.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = ctx
	after, err := InspectProcess(pid)
	if err != nil {
		t.Fatalf("InspectProcess after exit: %v", err)
	}
	if after.Alive {
		t.Errorf("expected Alive=false after child exit")
	}
}
