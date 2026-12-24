// Package version holds the release number. The file VERSION next to it is the
// only place where it is written; the release workflow reads the same file.
package version

import (
	_ "embed"
	"runtime/debug"
	"strings"
)

//go:embed VERSION
var number string

// Set by the image build. Channel is empty for releases from main.
var (
	Channel = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)

// Number returns the release number as vX.Y.Z.
func Number() string { return "v" + strings.TrimSpace(number) }

// Display returns the string shown in the footer and the log: the release number,
// for builds outside main followed by the channel and a short commit SHA.
func Display() string { return display(Number(), Channel, Commit, vcsRevision()) }

func display(number, channel, commit, vcs string) string {
	if channel == "" {
		return number
	}
	if commit == "" || commit == "unknown" {
		commit = vcs
	}
	if len(commit) > 7 {
		commit = commit[:7]
	}
	return strings.TrimSpace(number + " · " + channel + " " + commit)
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
