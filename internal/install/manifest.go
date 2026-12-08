package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ComponentRecord tracks a single koma-installed stack component.
type ComponentRecord struct {
	Version     string    `json:"version"`
	Asset       string    `json:"asset"`
	SHA256      string    `json:"sha256"`
	Files       []string  `json:"files"`
	InstalledAt time.Time `json:"installed_at"`
}

// Manifest tracks all binaries installed by `koma install` under bin/manifest.json.
type Manifest struct {
	Components map[string]ComponentRecord `json:"components"`
}

// LoadManifest reads manifest.json if present, or returns an empty Manifest.
func LoadManifest(path string) (*Manifest, error) {
	m := &Manifest{Components: map[string]ComponentRecord{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, nil
		}
		return nil, fmt.Errorf("read manifest %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, m); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	if m.Components == nil {
		m.Components = map[string]ComponentRecord{}
	}
	return m, nil
}

// SaveManifest atomically writes manifest.json.
func SaveManifest(path string, m *Manifest) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".manifest-*")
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
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
