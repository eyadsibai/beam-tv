// Package version identifies the Beam executable shared by all its entry points.
package version

import (
	"runtime/debug"
)

// release is filled by the release and package builds using -ldflags -X.
var release string

// Current is the packaged release, or the source revision for development builds.
func Current() string {
	if release != "" {
		return release
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		return buildVersion(info)
	}
	return "devel"
}

func buildVersion(info *debug.BuildInfo) string {
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	rev, modified := "", false
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			rev = setting.Value[:min(len(setting.Value), 12)]
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if rev != "" {
		v := "devel-" + rev
		if modified {
			v += "+dirty"
		}
		return v
	}
	return "devel"
}
