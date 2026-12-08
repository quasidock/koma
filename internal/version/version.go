package version

import "fmt"

// Build-time metadata populated via -ldflags.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// String returns a concise human-readable build identifier.
func String() string {
	if Commit == "" || Commit == "none" {
		return Version
	}
	short := Commit
	if len(short) > 7 {
		short = short[:7]
	}
	return fmt.Sprintf("%s (%s, %s)", Version, short, Date)
}
