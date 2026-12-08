package install

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quasidock/koma/internal/platform"
)

func buildTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestInstallerDownloadVerifyAndExtract(t *testing.T) {
	ctdArchive := buildTarGz(t, map[string]string{
		"bin/containerd.exe":                "fake-containerd",
		"bin/ctr.exe":                       "fake-ctr",
		"bin/containerd-shim-runhcs-v1.exe": "fake-shim",
		"README.txt":                        "ignored",
	})
	nerdArchive := buildTarGz(t, map[string]string{
		"nerdctl.exe": "fake-nerdctl",
	})
	cniArchive := buildZip(t, map[string]string{
		"nat.exe":        "fake-nat",
		"sdnbridge.exe":  "fake-sdnbridge",
		"sdnoverlay.exe": "fake-sdnoverlay",
	})

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/containerd/containerd/releases/latest":
			_ = json.NewEncoder(w).Encode(GitHubRelease{
				TagName: "v2.4.3",
				Assets: []GitHubAsset{
					{Name: "containerd-2.4.3-windows-amd64.tar.gz", BrowserDownloadURL: srv.URL + "/dl/ctd.tar.gz"},
					{Name: "containerd-2.4.3-windows-amd64.tar.gz.sha256sum", BrowserDownloadURL: srv.URL + "/dl/ctd.sha256"},
				},
			})
		case "/repos/containerd/nerdctl/releases/latest":
			_ = json.NewEncoder(w).Encode(GitHubRelease{
				TagName: "v2.4.3",
				Assets: []GitHubAsset{
					{Name: "nerdctl-2.4.3-windows-amd64.tar.gz", BrowserDownloadURL: srv.URL + "/dl/nerd.tar.gz"},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/dl/nerd.sha256sums"},
				},
			})
		case "/repos/microsoft/windows-container-networking/releases/latest":
			_ = json.NewEncoder(w).Encode(GitHubRelease{
				TagName: "v0.3.3",
				Assets: []GitHubAsset{
					{Name: "windows-container-networking-cni-amd64-v0.3.3.zip", BrowserDownloadURL: srv.URL + "/dl/cni.zip"},
					{Name: "windows-container-networking-cni-amd64-v0.3.3.zip.sha256", BrowserDownloadURL: srv.URL + "/dl/cni.sha256"},
				},
			})
		case "/dl/ctd.tar.gz":
			_, _ = w.Write(ctdArchive)
		case "/dl/ctd.sha256":
			fmt.Fprintf(w, "%s  containerd-2.4.3-windows-amd64.tar.gz\n", sha256Hex(ctdArchive))
		case "/dl/nerd.tar.gz":
			_, _ = w.Write(nerdArchive)
		case "/dl/nerd.sha256sums":
			fmt.Fprintf(w, "0000000000000000000000000000000000000000000000000000000000000000  other.tar.gz\n%s  nerdctl-2.4.3-windows-amd64.tar.gz\n", sha256Hex(nerdArchive))
		case "/dl/cni.zip":
			_, _ = w.Write(cniArchive)
		case "/dl/cni.sha256":
			fmt.Fprintf(w, "%s\n", sha256Hex(cniArchive))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	paths := platform.NewPaths(filepath.Join(tmp, "cfg"), filepath.Join(tmp, "data"))
	inst := &Installer{
		Paths: paths,
		Client: &GitHubClient{
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		},
	}

	// Dry-run must not write files.
	dryRes, err := inst.Install(context.Background(), Options{
		Components: []string{"all"},
		DryRun:     true,
		GOOS:       "windows",
		GOARCH:     "amd64",
	})
	if err != nil {
		t.Fatalf("dry-run Install: %v", err)
	}
	if len(dryRes) != 3 {
		t.Fatalf("expected 3 dry-run results, got %d", len(dryRes))
	}
	if _, err := os.Stat(paths.ManifestFile); !os.IsNotExist(err) {
		t.Errorf("dry-run should not write manifest.json")
	}

	// Real install.
	var logBuf bytes.Buffer
	res, err := inst.Install(context.Background(), Options{
		Components: []string{"all"},
		GOOS:       "windows",
		GOARCH:     "amd64",
		Out:        &logBuf,
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if len(res) != 3 {
		t.Fatalf("expected 3 installed results, got %d", len(res))
	}

	for _, f := range []string{
		filepath.Join(paths.BinDir, "containerd.exe"),
		filepath.Join(paths.BinDir, "ctr.exe"),
		filepath.Join(paths.BinDir, "containerd-shim-runhcs-v1.exe"),
		filepath.Join(paths.BinDir, "nerdctl.exe"),
		filepath.Join(paths.CNIBinDir, "nat.exe"),
		filepath.Join(paths.CNIBinDir, "sdnbridge.exe"),
		filepath.Join(paths.CNIBinDir, "sdnoverlay.exe"),
	} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("expected installed file %s: %v", f, err)
		}
	}

	// Re-running without --force must skip all 3.
	res2, err := inst.Install(context.Background(), Options{
		Components: []string{"all"},
		GOOS:       "windows",
		GOARCH:     "amd64",
	})
	if err != nil {
		t.Fatalf("second Install: %v", err)
	}
	for _, r := range res2 {
		if !r.Skipped {
			t.Errorf("expected %s to be skipped on second install", r.Component)
		}
	}
}

func TestInstallerRejectsChecksumMismatch(t *testing.T) {
	nerdArchive := buildTarGz(t, map[string]string{"nerdctl.exe": "tampered"})

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/containerd/nerdctl/releases/latest":
			_ = json.NewEncoder(w).Encode(GitHubRelease{
				TagName: "v2.4.3",
				Assets: []GitHubAsset{
					{Name: "nerdctl-2.4.3-windows-amd64.tar.gz", BrowserDownloadURL: srv.URL + "/dl/nerd.tar.gz"},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/dl/sums"},
				},
			})
		case "/dl/nerd.tar.gz":
			_, _ = w.Write(nerdArchive)
		case "/dl/sums":
			fmt.Fprintf(w, "%s  nerdctl-2.4.3-windows-amd64.tar.gz\n", strings.Repeat("a", 64))
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	paths := platform.NewPaths(filepath.Join(tmp, "cfg"), filepath.Join(tmp, "data"))
	inst := &Installer{
		Paths:  paths,
		Client: &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()},
	}

	_, err := inst.Install(context.Background(), Options{
		Components: []string{"nerdctl"},
		GOOS:       "windows",
		GOARCH:     "amd64",
	})
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(paths.BinDir, "nerdctl.exe")); !os.IsNotExist(statErr) {
		t.Errorf("tampered binary must not be extracted")
	}
}

func TestArchiveRejectsPathTraversal(t *testing.T) {
	tmp := t.TempDir()

	badTar := filepath.Join(tmp, "bad.tar.gz")
	if err := os.WriteFile(badTar, buildTarGz(t, map[string]string{"../../evil.exe": "boom"}), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractBinariesFromTarGz(badTar, filepath.Join(tmp, "out"), map[string]bool{"evil.exe": true}); err == nil {
		t.Errorf("expected TarSlip path traversal error")
	}

	badZip := filepath.Join(tmp, "bad.zip")
	if err := os.WriteFile(badZip, buildZip(t, map[string]string{"../evil.exe": "boom"}), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractBinariesFromZip(badZip, filepath.Join(tmp, "out"), map[string]bool{"evil.exe": true}); err == nil {
		t.Errorf("expected ZipSlip path traversal error")
	}
}
