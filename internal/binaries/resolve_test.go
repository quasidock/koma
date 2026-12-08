package binaries

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/quasidock/koma/internal/platform"
)

func TestParseVersionOutput(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"containerd github.com/containerd/containerd/v2 v2.4.2 b7a25261e029d68978bbf290df0a62fc819b3c51\n", "2.4.2"},
		{"ctr github.com/containerd/containerd/v2 v2.4.2\n", "2.4.2"},
		{"nerdctl version 2.4.2\n", "2.4.2"},
		{"containerd containerd.io v1.7.25 abc123", "1.7.25"},
		{"nerdctl version 2.0.0-rc.1", "2.0.0-rc.1"},
	}
	for _, tc := range tests {
		if got := ParseVersionOutput(tc.in); got != tc.want {
			t.Errorf("ParseVersionOutput(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolverPrecedence(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "koma-bin")
	overrideDir := filepath.Join(tmp, "override")
	pathDir := filepath.Join(tmp, "sys-path")
	for _, d := range []string{binDir, overrideDir, pathDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	exe := platform.ExecutableName("containerd")
	komaBin := filepath.Join(binDir, exe)
	overrideBin := filepath.Join(overrideDir, exe)
	pathBin := filepath.Join(pathDir, exe)
	for _, f := range []string{komaBin, overrideBin, pathBin} {
		if err := os.WriteFile(f, []byte("stub"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Config override wins over everything.
	r := NewResolver(binDir, Overrides{Containerd: overrideBin})
	r.LookPath = func(string) (string, error) { return pathBin, nil }
	got, err := r.Resolve(ToolContainerd)
	if err != nil {
		t.Fatalf("Resolve override: %v", err)
	}
	if got.Source != SourceConfig || got.Path != overrideBin {
		t.Errorf("got %+v, want config %s", got, overrideBin)
	}

	// 2. koma bin wins over PATH when no override.
	r = NewResolver(binDir, Overrides{})
	r.LookPath = func(string) (string, error) { return pathBin, nil }
	got, err = r.Resolve(ToolContainerd)
	if err != nil {
		t.Fatalf("Resolve koma-bin: %v", err)
	}
	if got.Source != SourceKomaBin || got.Path != komaBin {
		t.Errorf("got %+v, want koma-bin %s", got, komaBin)
	}

	// 3. Falls back to PATH when not in koma bin.
	r = NewResolver(filepath.Join(tmp, "empty-bin"), Overrides{})
	r.LookPath = func(string) (string, error) { return pathBin, nil }
	got, err = r.Resolve(ToolContainerd)
	if err != nil {
		t.Fatalf("Resolve path: %v", err)
	}
	if got.Source != SourcePath || got.Path != pathBin {
		t.Errorf("got %+v, want path %s", got, pathBin)
	}

	// 4. Returns clear error when missing everywhere.
	r.LookPath = func(string) (string, error) { return "", errors.New("not found") }
	if _, err := r.Resolve(ToolContainerd); err == nil {
		t.Errorf("expected error when binary missing")
	}
}
