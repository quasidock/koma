package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quasidock/koma/internal/config"
	"github.com/quasidock/koma/internal/platform"
)

func TestFormatShellEnv(t *testing.T) {
	entries := []EnvEntry{
		{Key: "CONTAINERD_ADDRESS", Value: `\\.\pipe\koma-containerd-test`},
		{Key: "NERDCTL_TOML", Value: `C:\Users\O'Brien\AppData\Roaming\koma\nerdctl.toml`},
	}
	extra := []string{`C:\Users\Test\AppData\Local\koma\bin`}

	ps, err := FormatShellEnv(entries, extra, "powershell", false)
	if err != nil {
		t.Fatalf("powershell: %v", err)
	}
	if !strings.Contains(ps, `$env:CONTAINERD_ADDRESS = '\\.\pipe\koma-containerd-test'`) {
		t.Errorf("unexpected powershell output:\n%s", ps)
	}
	if !strings.Contains(ps, `O''Brien`) {
		t.Errorf("expected PowerShell single quote escaping:\n%s", ps)
	}

	psUnset, err := FormatShellEnv(entries, extra, "powershell", true)
	if err != nil {
		t.Fatalf("powershell unset: %v", err)
	}
	if !strings.Contains(psUnset, "Remove-Item Env:CONTAINERD_ADDRESS") {
		t.Errorf("unexpected powershell unset output:\n%s", psUnset)
	}

	cmdOut, err := FormatShellEnv(entries, extra, "cmd", false)
	if err != nil {
		t.Fatalf("cmd: %v", err)
	}
	if !strings.Contains(cmdOut, `set "CONTAINERD_ADDRESS=\\.\pipe\koma-containerd-test"`) {
		t.Errorf("unexpected cmd output:\n%s", cmdOut)
	}

	bashOut, err := FormatShellEnv(entries, extra, "bash", false)
	if err != nil {
		t.Fatalf("bash: %v", err)
	}
	if !strings.Contains(bashOut, `export CONTAINERD_ADDRESS='\\.\pipe\koma-containerd-test'`) {
		t.Errorf("unexpected bash output:\n%s", bashOut)
	}
	if !strings.Contains(bashOut, `O'\''Brien`) {
		t.Errorf("expected POSIX single quote escaping:\n%s", bashOut)
	}

	fishOut, err := FormatShellEnv(entries, extra, "fish", false)
	if err != nil {
		t.Fatalf("fish: %v", err)
	}
	if !strings.Contains(fishOut, `set -gx CONTAINERD_ADDRESS`) {
		t.Errorf("unexpected fish output:\n%s", fishOut)
	}

	if _, err := FormatShellEnv(entries, extra, "nushell", false); err == nil {
		t.Errorf("expected error for unsupported shell")
	}
}

func TestBuildProcessEnvDeduplicatesAndOverrides(t *testing.T) {
	tmp := t.TempDir()
	paths := platform.NewPaths(filepath.Join(tmp, "cfg"), filepath.Join(tmp, "data"))
	cfg := config.Default(paths, platform.Endpoint{
		GRPC:  `\\.\pipe\koma-test`,
		TTRPC: `\\.\pipe\koma-test.ttrpc`,
	})
	base := []string{
		"CONTAINERD_ADDRESS=old-addr",
		"PATH=" + paths.BinDir + string(os.PathListSeparator) + `C:\Windows\System32`,
		"FOO=bar",
	}

	env := BuildProcessEnv(base, ManagedEnv(paths, cfg), []string{paths.BinDir, `C:\Extra\Bin`})

	addrCount := 0
	var gotAddr, gotPath string
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "CONTAINERD_ADDRESS":
			addrCount++
			gotAddr = v
		case "PATH":
			gotPath = v
		}
	}
	if addrCount != 1 || gotAddr != `\\.\pipe\koma-test` {
		t.Errorf("expected single overridden CONTAINERD_ADDRESS, got count=%d val=%q", addrCount, gotAddr)
	}
	if strings.Count(strings.ToLower(gotPath), strings.ToLower(paths.BinDir)) != 1 {
		t.Errorf("expected deduplicated BinDir in PATH, got %q", gotPath)
	}
}

func TestIsLocalOnlyInvocation(t *testing.T) {
	if !isLocalOnlyInvocation(nil) {
		t.Errorf("empty args should be local-only")
	}
	if !isLocalOnlyInvocation([]string{"run", "--help"}) {
		t.Errorf("subcommand --help should be local-only")
	}
	if isLocalOnlyInvocation([]string{"ps", "-a"}) {
		t.Errorf("ps -a requires daemon")
	}
}
