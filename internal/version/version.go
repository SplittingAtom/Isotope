// Package version holds the build's version, set by CI through -ldflags.
package version

import "fmt"

// Set at link time. The defaults mark a development build.
var (
	Version = "dev"
	Commit  = "unknown"
)

// String describes the build of the named binary.
func String(binary string) string {
	return fmt.Sprintf("%s %s (commit %s)", binary, Version, Commit)
}
