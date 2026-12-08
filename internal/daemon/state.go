package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/quasidock/koma/internal/platform"
)

// State persists the managed containerd daemon identity in run/daemon.json.
type State struct {
	PID          int       `json:"pid"`
	CreateTime   time.Time `json:"create_time,omitempty"`
	ExePath      string    `json:"exe_path"`
	GRPCAddress  string    `json:"grpc_address"`
	TTRPCAddress string    `json:"ttrpc_address"`
	ConfigPath   string    `json:"config_path"`
	LogPath      string    `json:"log_path"`
	StartedAt    time.Time `json:"started_at"`
}

// LoadState reads daemon.json from path. Returns (nil, nil) if the file does not exist.
func LoadState(path string) (*State, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read daemon state %s: %w", path, err)
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("parse daemon state %s: %w", path, err)
	}
	return &st, nil
}

// SaveState atomically persists daemon.json to path.
func SaveState(path string, st *State) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create run dir: %w", err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal daemon state: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), ".daemon-state-*")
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

// RemoveState deletes daemon.json if present.
func RemoveState(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// MatchesProcess verifies that live process info belongs to the exact daemon
// recorded in st (guarding against OS PID reuse).
func MatchesProcess(st *State, info platform.ProcessInfo) bool {
	if st == nil || st.PID <= 0 || !info.Alive || info.PID != st.PID {
		return false
	}
	// If we recorded a process creation time on Windows, require the live
	// process to report a matching creation time (within 2s). If CreateTime is
	// missing on the live probe (e.g. ACCESS_DENIED for a SYSTEM process),
	// treat it as non-matching.
	if !st.CreateTime.IsZero() {
		if info.CreateTime.IsZero() {
			return false
		}
		diff := st.CreateTime.Sub(info.CreateTime)
		if diff < 0 {
			diff = -diff
		}
		if diff > 2*time.Second {
			return false
		}
	}
	if st.ExePath != "" && info.ExePath != "" {
		if !strings.EqualFold(filepath.Base(st.ExePath), filepath.Base(info.ExePath)) {
			return false
		}
	}
	return true
}
