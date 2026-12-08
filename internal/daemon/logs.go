package daemon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const DefaultMaxLogBytes int64 = 10 << 20 // 10 MiB

// RotateIfNeeded renames logPath to logPath+".1" when its size meets or exceeds maxBytes.
func RotateIfNeeded(logPath string, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLogBytes
	}
	info, err := os.Stat(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Size() < maxBytes {
		return nil
	}
	backup := logPath + ".1"
	_ = os.Remove(backup)
	return os.Rename(logPath, backup)
}

// ReadTailLines returns the last n lines from path (or all lines if n <= 0).
func ReadTailLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var lines []string
	sc := bufio.NewScanner(f)
	// Allow long containerd JSON/log lines up to 1 MiB.
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if n > 0 && len(lines) > n {
		return lines[len(lines)-n:], nil
	}
	return lines, nil
}

// TailFile writes the last n lines of path to out and, if follow is true,
// continuously streams appended bytes until ctx is canceled.
func TailFile(ctx context.Context, path string, lines int, follow bool, out io.Writer) error {
	tailLines, err := ReadTailLines(path, lines)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("log file %s does not exist yet (has the daemon been started?)", path)
		}
		return err
	}
	for _, line := range tailLines {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	if !follow {
		return nil
	}

	var offset int64
	if st, err := os.Stat(path); err == nil {
		offset = st.Size()
	}

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	buf := make([]byte, 16*1024)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			st, err := os.Stat(path)
			if err != nil {
				continue
			}
			// Handle log rotation / truncation cleanly.
			if st.Size() < offset {
				offset = 0
			}
			if st.Size() == offset {
				continue
			}
			f, err := os.Open(path)
			if err != nil {
				continue
			}
			if _, err := f.Seek(offset, io.SeekStart); err == nil {
				for {
					n, rerr := f.Read(buf)
					if n > 0 {
						if _, werr := out.Write(buf[:n]); werr != nil {
							_ = f.Close()
							return werr
						}
						offset += int64(n)
					}
					if rerr != nil {
						break
					}
				}
			}
			_ = f.Close()
		}
	}
}

// FormatLogSnippet reads up to n recent lines from path for error diagnostics.
func FormatLogSnippet(path string, n int) string {
	lines, err := ReadTailLines(path, n)
	if err != nil || len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n")
}
