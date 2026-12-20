package version

import (
	"runtime/debug"
	"testing"
)

func TestBuildVersionFallback(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct{ name, module, rev, modified, want string }{
		{"dirty source", "(devel)", revision, "true", "devel-0123456789ab+dirty"},
		{"clean source", "(devel)", revision, "false", "devel-0123456789ab"},
		{"short revision", "", "abc", "true", "devel-abc+dirty"},
		{"module release", "v0.10.1", revision, "true", "v0.10.1"},
		{"unknown", "(devel)", "", "true", "devel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &debug.BuildInfo{Main: debug.Module{Version: tc.module}, Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: tc.rev}, {Key: "vcs.modified", Value: tc.modified}}}
			if got := buildVersion(info); got != tc.want {
				t.Errorf("version=%q, want %q", got, tc.want)
			}
		})
	}
}
