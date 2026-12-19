// Package version reports the version of tg and how it was built.
package version

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

// Version is the release version. A release build sets it with
// -ldflags "-X github.com/SeanSobey/tool-gateway/internal/version.Version=1.2.3".
var Version = "0.0.0-dev"

// String returns the version and build details on one line each.
func String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "tg %s\n", Version)
	fmt.Fprintf(&b, "go: %s %s/%s\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	if info, ok := debug.ReadBuildInfo(); ok {
		var rev, when, modified string
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.time":
				when = s.Value
			case "vcs.modified":
				modified = s.Value
			}
		}
		if rev != "" {
			if modified == "true" {
				rev += " (with uncommitted changes)"
			}
			fmt.Fprintf(&b, "commit: %s\n", rev)
		}
		if when != "" {
			fmt.Fprintf(&b, "commit time: %s\n", when)
		}
	}
	return b.String()
}
