package install

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/quasidock/koma/internal/platform"
)

// Options configures a `koma install` run.
type Options struct {
	Components        []string
	ContainerdVersion string
	NerdctlVersion    string
	CNIVersion        string
	Force             bool
	DryRun            bool
	GOOS              string
	GOARCH            string
	Out               io.Writer
}

// Result summarizes an installed (or dry-run planned) component.
type Result struct {
	Component string
	Version   string
	Asset     string
	SHA256    string
	Files     []string
	Skipped   bool
	DryRun    bool
}

type componentSpec struct {
	Name          string
	Owner         string
	Repo          string
	ArchiveFormat string // "tar.gz" or "zip"
	DestDir       func(paths platform.Paths) string
	AssetName     func(ver, goos, goarch string) string
	ChecksumAsset func(assetName string) string
	WantedBins    func(goos string) map[string]bool
}

// Installer downloads, verifies, and extracts user-space stack binaries.
type Installer struct {
	Paths  platform.Paths
	Client *GitHubClient
}

// NewInstaller constructs an Installer using the default GitHubClient.
func NewInstaller(paths platform.Paths) *Installer {
	return &Installer{
		Paths:  paths,
		Client: NewGitHubClient(),
	}
}

// Install resolves, verifies, and installs the requested components.
func (i *Installer) Install(ctx context.Context, opts Options) ([]Result, error) {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	components, err := expandComponents(opts.Components)
	if err != nil {
		return nil, err
	}

	manifest, err := LoadManifest(i.Paths.ManifestFile)
	if err != nil {
		return nil, err
	}

	var results []Result
	for _, name := range components {
		spec, err := specForComponent(name, goos)
		if err != nil {
			return results, err
		}
		pin := versionPin(opts, name)
		res, err := i.installOne(ctx, spec, pin, goos, goarch, opts.Force, opts.DryRun, manifest, out)
		if err != nil {
			return results, fmt.Errorf("install %s: %w", name, err)
		}
		results = append(results, res)
	}

	if !opts.DryRun {
		if err := SaveManifest(i.Paths.ManifestFile, manifest); err != nil {
			return results, err
		}
	}
	return results, nil
}

func expandComponents(req []string) ([]string, error) {
	if len(req) == 0 {
		return []string{"containerd", "nerdctl"}, nil
	}
	seen := make(map[string]bool)
	var out []string
	add := func(c string) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, item := range req {
		switch strings.ToLower(strings.TrimSpace(item)) {
		case "all":
			add("containerd")
			add("nerdctl")
			add("cni")
		case "containerd", "nerdctl", "cni":
			add(strings.ToLower(strings.TrimSpace(item)))
		default:
			return nil, fmt.Errorf("unknown component %q (supported: containerd, nerdctl, cni, all)", item)
		}
	}
	return out, nil
}

func versionPin(opts Options, component string) string {
	switch component {
	case "containerd":
		return opts.ContainerdVersion
	case "nerdctl":
		return opts.NerdctlVersion
	case "cni":
		return opts.CNIVersion
	default:
		return ""
	}
}

func specForComponent(name, goos string) (componentSpec, error) {
	switch name {
	case "containerd":
		return componentSpec{
			Name:          "containerd",
			Owner:         "containerd",
			Repo:          "containerd",
			ArchiveFormat: "tar.gz",
			DestDir:       func(p platform.Paths) string { return p.BinDir },
			AssetName: func(ver, osName, arch string) string {
				return fmt.Sprintf("containerd-%s-%s-%s.tar.gz", ver, osName, arch)
			},
			ChecksumAsset: func(assetName string) string {
				return assetName + ".sha256sum"
			},
			WantedBins: func(osName string) map[string]bool {
				if osName == "windows" {
					return map[string]bool{
						"containerd.exe":                true,
						"ctr.exe":                       true,
						"containerd-shim-runhcs-v1.exe": true,
					}
				}
				return map[string]bool{
					"containerd":              true,
					"ctr":                     true,
					"containerd-shim-runc-v2": true,
				}
			},
		}, nil
	case "nerdctl":
		return componentSpec{
			Name:          "nerdctl",
			Owner:         "containerd",
			Repo:          "nerdctl",
			ArchiveFormat: "tar.gz",
			DestDir:       func(p platform.Paths) string { return p.BinDir },
			AssetName: func(ver, osName, arch string) string {
				return fmt.Sprintf("nerdctl-%s-%s-%s.tar.gz", ver, osName, arch)
			},
			ChecksumAsset: func(string) string {
				return "SHA256SUMS"
			},
			WantedBins: func(osName string) map[string]bool {
				if osName == "windows" {
					return map[string]bool{"nerdctl.exe": true}
				}
				return map[string]bool{"nerdctl": true}
			},
		}, nil
	case "cni":
		if goos != "windows" {
			return componentSpec{}, fmt.Errorf("cni provisioning in koma v1 currently targets Windows (microsoft/windows-container-networking)")
		}
		return componentSpec{
			Name:          "cni",
			Owner:         "microsoft",
			Repo:          "windows-container-networking",
			ArchiveFormat: "zip",
			DestDir:       func(p platform.Paths) string { return p.CNIBinDir },
			AssetName: func(ver, _, arch string) string {
				return fmt.Sprintf("windows-container-networking-cni-%s-v%s.zip", arch, ver)
			},
			ChecksumAsset: func(assetName string) string {
				return assetName + ".sha256"
			},
			WantedBins: func(string) map[string]bool {
				return map[string]bool{
					"nat.exe":        true,
					"sdnbridge.exe":  true,
					"sdnoverlay.exe": true,
				}
			},
		}, nil
	default:
		return componentSpec{}, fmt.Errorf("unsupported component %q", name)
	}
}

func (i *Installer) installOne(
	ctx context.Context,
	spec componentSpec,
	pin, goos, goarch string,
	force, dryRun bool,
	manifest *Manifest,
	out io.Writer,
) (Result, error) {
	rel, err := i.Client.GetRelease(ctx, spec.Owner, spec.Repo, pin)
	if err != nil {
		return Result{}, err
	}
	ver := strings.TrimPrefix(rel.TagName, "v")
	assetName := spec.AssetName(ver, goos, goarch)
	checksumName := spec.ChecksumAsset(assetName)

	asset := findAsset(rel.Assets, assetName)
	if asset == nil {
		return Result{}, fmt.Errorf("release %s of %s/%s has no asset named %q", rel.TagName, spec.Owner, spec.Repo, assetName)
	}
	checksumAsset := findAsset(rel.Assets, checksumName)
	if checksumAsset == nil {
		return Result{}, fmt.Errorf("release %s of %s/%s has no checksum asset %q", rel.TagName, spec.Owner, spec.Repo, checksumName)
	}

	destDir := spec.DestDir(i.Paths)
	if rec, ok := manifest.Components[spec.Name]; ok && !force && rec.Version == ver && allFilesExist(rec.Files) {
		fmt.Fprintf(out, "[%s] v%s already installed in %s (use --force to reinstall)\n", spec.Name, ver, destDir)
		return Result{
			Component: spec.Name,
			Version:   ver,
			Asset:     assetName,
			SHA256:    rec.SHA256,
			Files:     rec.Files,
			Skipped:   true,
			DryRun:    dryRun,
		}, nil
	}

	if dryRun {
		fmt.Fprintf(out, "[%s] dry-run: would download %s (v%s) -> %s\n", spec.Name, asset.Name, ver, destDir)
		return Result{
			Component: spec.Name,
			Version:   ver,
			Asset:     asset.Name,
			DryRun:    true,
		}, nil
	}

	fmt.Fprintf(out, "[%s] fetching checksum %s...\n", spec.Name, checksumAsset.Name)
	checksumBytes, err := i.Client.DownloadBytes(ctx, checksumAsset.BrowserDownloadURL)
	if err != nil {
		return Result{}, fmt.Errorf("download checksum: %w", err)
	}
	expectedHash, err := ParseChecksum(checksumBytes, asset.Name)
	if err != nil {
		return Result{}, err
	}

	tmpDir, err := os.MkdirTemp("", "koma-dl-*")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(tmpDir)

	archivePath := filepath.Join(tmpDir, asset.Name)
	fmt.Fprintf(out, "[%s] downloading %s (v%s)...\n", spec.Name, asset.Name, ver)
	if _, err := i.Client.DownloadToFile(ctx, asset.BrowserDownloadURL, archivePath); err != nil {
		return Result{}, fmt.Errorf("download archive: %w", err)
	}

	actualHash, err := VerifySHA256(archivePath, expectedHash)
	if err != nil {
		return Result{}, err
	}
	fmt.Fprintf(out, "[%s] verified SHA-256 (%s...)\n", spec.Name, actualHash[:12])

	var extracted []string
	wanted := spec.WantedBins(goos)
	switch spec.ArchiveFormat {
	case "tar.gz":
		extracted, err = ExtractBinariesFromTarGz(archivePath, destDir, wanted)
	case "zip":
		extracted, err = ExtractBinariesFromZip(archivePath, destDir, wanted)
	default:
		err = fmt.Errorf("unsupported archive format %q", spec.ArchiveFormat)
	}
	if err != nil {
		return Result{}, err
	}

	manifest.Components[spec.Name] = ComponentRecord{
		Version:     ver,
		Asset:       asset.Name,
		SHA256:      actualHash,
		Files:       extracted,
		InstalledAt: time.Now().UTC(),
	}

	fmt.Fprintf(out, "[%s] installed v%s (%d files) into %s\n", spec.Name, ver, len(extracted), destDir)
	return Result{
		Component: spec.Name,
		Version:   ver,
		Asset:     asset.Name,
		SHA256:    actualHash,
		Files:     extracted,
	}, nil
}

func findAsset(assets []GitHubAsset, name string) *GitHubAsset {
	for idx := range assets {
		if strings.EqualFold(assets[idx].Name, name) {
			return &assets[idx]
		}
	}
	return nil
}

func allFilesExist(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			return false
		}
	}
	return true
}
