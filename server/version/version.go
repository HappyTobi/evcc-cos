// Package version holds build metadata. The values are overridden at build
// time via -ldflags "-X github.com/HappyTobi/evcc-cos/server/version.Version=…".
package version

// Build metadata. Defaults are used for `go run` / un-stamped builds.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// Info is a serializable snapshot of the build metadata.
type Info struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Date    string `json:"date"`
}

// Get returns the current build metadata.
func Get() Info {
	return Info{Version: Version, Commit: Commit, Date: Date}
}
