package version

import (
	"regexp"
	"runtime/debug"
	"strings"
)

var (
	Version = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)

var semver = regexp.MustCompile(`^v?\d+\.\d+\.\d+([-+].+)?$`)

// Display returns the string shown in the footer: release builds show the tag
// (v1.2.3); channel and local builds show the channel and a short commit SHA.
func Display() string {
	return display(Version, Commit, vcsRevision())
}

func display(version, commit, vcs string) string {
	if semver.MatchString(version) {
		return "v" + strings.TrimPrefix(version, "v")
	}
	if commit == "" || commit == "unknown" {
		commit = vcs
	}
	if len(commit) > 7 {
		commit = commit[:7]
	}
	if commit == "" || commit == "unknown" {
		return version
	}
	return version + " · " + commit
}

// vcsRevision covers plain `go build` binaries that carry no linker flags.
func vcsRevision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" {
			return setting.Value
		}
	}
	return ""
}
