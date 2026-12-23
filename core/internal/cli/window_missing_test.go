package cli

import (
	"strings"
	"testing"
)

// The .deb and .rpm packages, whose program is /usr/bin/rimokon itself, have no windows: a reinstall
// wouldn't bring them (#773). From anywhere else, one would.
func TestAPackageWithoutTheWindowsSaysSo(t *testing.T) {
	for bin, says := range map[string]string{
		"/usr/bin":              "aren't in the .deb and .rpm packages yet",
		"/usr/lib/beam-tv/bin":  "update or reinstall Rimokon",
		"/usr/local/bin":        "update or reinstall Rimokon",
		"/home/me/dev/beam/bin": "update or reinstall Rimokon",
	} {
		got := missingWindowApp(bin)
		if !strings.Contains(got, says) || strings.Contains(got, "reinstall") != (bin != "/usr/bin") {
			t.Errorf("%s: %s", bin, got)
		}
	}
}
