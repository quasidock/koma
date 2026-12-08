package binaries

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/quasidock/koma/internal/platform"
)

// Tool identifies a binary in the containerd stack.
type Tool string

const (
	ToolContainerd Tool = "containerd"
	ToolCtr        Tool = "ctr"
	ToolNerdctl    Tool = "nerdctl"
	ToolRunhcsShim Tool = "containerd-shim-runhcs-v1"
)

// Source indicates where a resolved binary was found.
type Source string

const (
	SourceConfig  Source = "config"
	SourceKomaBin Source = "koma-bin"
	SourcePath    Source = "path"
)

// Resolved describes a located binary and its discovery source.
type Resolved struct {
	Tool   Tool   `json:"tool"`
	Path   string `json:"path"`
	Source Source `json:"source"`
}

// Overrides maps explicit binary paths configured in koma.toml.
type Overrides struct {
	Containerd string
	Ctr        string
	Nerdctl    string
	RunhcsShim string
}

// Resolver locates stack binaries using precedence: config override -> koma bin -> PATH.
type Resolver struct {
	BinDir    string
	Overrides Overrides
	LookPath  func(file string) (string, error)
}

// NewResolver constructs a Resolver for binDir and optional config overrides.
func NewResolver(binDir string, overrides Overrides) *Resolver {
	return &Resolver{
		BinDir:    binDir,
		Overrides: overrides,
		LookPath:  exec.LookPath,
	}
}

func (r *Resolver) overrideFor(t Tool) string {
	switch t {
	case ToolContainerd:
		return strings.TrimSpace(r.Overrides.Containerd)
	case ToolCtr:
		return strings.TrimSpace(r.Overrides.Ctr)
	case ToolNerdctl:
		return strings.TrimSpace(r.Overrides.Nerdctl)
	case ToolRunhcsShim:
		return strings.TrimSpace(r.Overrides.RunhcsShim)
	default:
		return ""
	}
}

// Resolve locates tool following precedence: explicit config -> koma BinDir -> PATH.
func (r *Resolver) Resolve(t Tool) (Resolved, error) {
	if ov := r.overrideFor(t); ov != "" {
		st, err := os.Stat(ov)
		if err != nil {
			return Resolved{}, fmt.Errorf("configured %s binary %q not found: %w", t, ov, err)
		}
		if st.IsDir() {
			return Resolved{}, fmt.Errorf("configured %s binary %q is a directory", t, ov)
		}
		abs, _ := filepath.Abs(ov)
		if abs == "" {
			abs = ov
		}
		return Resolved{Tool: t, Path: abs, Source: SourceConfig}, nil
	}

	exeName := platform.ExecutableName(string(t))

	if r.BinDir != "" {
		candidate := filepath.Join(r.BinDir, exeName)
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			abs, _ := filepath.Abs(candidate)
			if abs == "" {
				abs = candidate
			}
			return Resolved{Tool: t, Path: abs, Source: SourceKomaBin}, nil
		}
	}

	look := r.LookPath
	if look == nil {
		look = exec.LookPath
	}
	if found, err := look(exeName); err == nil {
		abs, _ := filepath.Abs(found)
		if abs == "" {
			abs = found
		}
		return Resolved{Tool: t, Path: abs, Source: SourcePath}, nil
	}

	return Resolved{}, fmt.Errorf("%s binary not found in %q or PATH (run `koma install` to download it)", exeName, r.BinDir)
}

var semverRe = regexp.MustCompile(`v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)`)

// ParseVersionOutput extracts a normalized semver (without leading "v") from
// `containerd --version`, `ctr --version`, or `nerdctl --version` output.
func ParseVersionOutput(out string) string {
	line := strings.TrimSpace(out)
	if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if m := semverRe.FindStringSubmatch(line); len(m) == 2 {
		return m[1]
	}
	return line
}

// ProbeVersion runs `<path> --version` with a short timeout and returns the
// normalized version string.
func ProbeVersion(ctx context.Context, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("empty binary path")
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(pctx, path, "--version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("run %s --version: %w (%s)", filepath.Base(path), err, strings.TrimSpace(string(out)))
	}
	return ParseVersionOutput(string(out)), nil
}

// ExtraPATHDirs returns deduplicated directories to prepend to PATH so
// containerd can discover shims (e.g. containerd-shim-runhcs-v1.exe) and
// user shells can locate koma-managed binaries.
func ExtraPATHDirs(binDir, cniBinDir, containerdPath string) []string {
	candidates := []string{binDir}
	if containerdPath != "" {
		candidates = append(candidates, filepath.Dir(containerdPath))
	}
	if cniBinDir != "" {
		candidates = append(candidates, cniBinDir)
	}

	seen := make(map[string]struct{}, len(candidates))
	var out []string
	for _, dir := range candidates {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		clean := filepath.Clean(dir)
		key := clean
		if runtime.GOOS == "windows" {
			key = strings.ToLower(clean)
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, clean)
	}
	return out
}

// ListCNIPlugins returns executable plugin filenames present in cniBinDir.
func ListCNIPlugins(cniBinDir string) []string {
	entries, err := os.ReadDir(cniBinDir)
	if err != nil {
		return nil
	}
	var plugins []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
			continue
		}
		plugins = append(plugins, name)
	}
	return plugins
}
