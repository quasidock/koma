package config

import (
	"strconv"
	"strings"
)

// DetectContainerdConfigVersion maps a normalized containerd semver string
// (e.g. "2.4.2", "2.2.0", "1.7.25") to the native containerd config schema version:
//   - >= 2.4 -> version 4 (server plugins moved under plugins.'io.containerd.server.v1.*')
//   - 2.0..2.3 -> version 3 (top-level [grpc] and [ttrpc])
//   - 1.x -> version 2
//
// When versionStr is empty or unparseable, it defaults to 4.
func DetectContainerdConfigVersion(versionStr string) int {
	v := strings.TrimSpace(strings.TrimPrefix(versionStr, "v"))
	if v == "" {
		return 4
	}
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return 4
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 4
	}
	switch {
	case major < 2:
		return 2
	case major == 2 && minor < 4:
		return 3
	default:
		return 4
	}
}
