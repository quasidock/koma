package install

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ParseChecksum locates the SHA-256 hex digest for assetName inside either a
// single-checksum file (`.sha256sum` / `.sha256`) or a multi-entry `SHA256SUMS`.
func ParseChecksum(content []byte, assetName string) (string, error) {
	lines := strings.Split(string(content), "\n")
	var singleHash string
	nonEmpty := 0

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		nonEmpty++
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		hash := strings.ToLower(fields[0])
		if !isHexSHA256(hash) {
			continue
		}
		if len(fields) == 1 {
			singleHash = hash
			continue
		}
		// Strip optional leading "*" (binary mode indicator) or directory prefix.
		name := strings.TrimPrefix(fields[1], "*")
		if strings.EqualFold(path.Base(strings.ReplaceAll(name, `\`, "/")), assetName) {
			return hash, nil
		}
		if nonEmpty == 1 {
			singleHash = hash
		}
	}

	// If the checksum file had a single digest line (e.g. `<asset>.sha256`), accept it.
	if nonEmpty == 1 && singleHash != "" {
		return singleHash, nil
	}
	return "", fmt.Errorf("checksum for %q not found in checksum file", assetName)
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// VerifySHA256 computes the SHA-256 digest of filePath and compares it to expectedHex.
func VerifySHA256(filePath, expectedHex string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actual, strings.TrimSpace(expectedHex)) {
		return actual, fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", filepath.Base(filePath), expectedHex, actual)
	}
	return actual, nil
}

// validateArchiveEntry rejects TarSlip/ZipSlip path traversal entries.
func validateArchiveEntry(entryName string) error {
	clean := strings.ReplaceAll(entryName, `\`, "/")
	if strings.HasPrefix(clean, "/") || strings.Contains(clean, ":") {
		return fmt.Errorf("unsafe absolute archive path %q", entryName)
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == ".." {
			return fmt.Errorf("unsafe archive path traversal %q", entryName)
		}
	}
	return nil
}

// ExtractBinariesFromTarGz safely extracts matching binary filenames (by lowercase
// basename) from a .tar.gz archive directly into destDir using atomic replacement.
func ExtractBinariesFromTarGz(archivePath, destDir string, wanted map[string]bool) ([]string, error) {
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("open gzip %s: %w", archivePath, err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	var extracted []string

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar %s: %w", archivePath, err)
		}
		if err := validateArchiveEntry(hdr.Name); err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := path.Base(strings.ReplaceAll(hdr.Name, `\`, "/"))
		if !wanted[strings.ToLower(base)] {
			continue
		}
		dst := filepath.Join(destDir, base)
		if err := writeReaderAtomic(dst, tr, 0o755); err != nil {
			return nil, err
		}
		extracted = append(extracted, dst)
	}

	if len(extracted) == 0 {
		return nil, fmt.Errorf("no expected binaries found in %s", filepath.Base(archivePath))
	}
	return extracted, nil
}

// ExtractBinariesFromZip safely extracts matching binary filenames from a .zip archive.
func ExtractBinariesFromZip(archivePath, destDir string, wanted map[string]bool) ([]string, error) {
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return nil, err
	}
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("open zip %s: %w", archivePath, err)
	}
	defer zr.Close()

	var extracted []string
	for _, zf := range zr.File {
		if err := validateArchiveEntry(zf.Name); err != nil {
			return nil, err
		}
		if zf.FileInfo().IsDir() {
			continue
		}
		base := path.Base(strings.ReplaceAll(zf.Name, `\`, "/"))
		if !wanted[strings.ToLower(base)] {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, err
		}
		dst := filepath.Join(destDir, base)
		werr := writeReaderAtomic(dst, rc, 0o755)
		_ = rc.Close()
		if werr != nil {
			return nil, werr
		}
		extracted = append(extracted, dst)
	}

	if len(extracted) == 0 {
		return nil, fmt.Errorf("no expected binaries found in %s", filepath.Base(archivePath))
	}
	return extracted, nil
}

func writeReaderAtomic(dst string, r io.Reader, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".koma-install-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		return err
	}
	_ = tmp.Chmod(perm)
	if err := tmp.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmpName, dst); err != nil {
		// On Windows, replacing a running executable fails with Access Denied / sharing violation.
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("cannot replace %s (file may be in use by a running containerd daemon — run `koma daemon stop` first): %w", dst, err)
		}
		return fmt.Errorf("install binary %s: %w", dst, err)
	}
	cleanup = false
	return nil
}
