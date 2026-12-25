package cli

import (
	"strings"
	"testing"
)

// What sends a TV a video or photos leaves out one that takes neither: a Roku, or one on a cable.
func TestATVThatTakesNoCast(t *testing.T) {
	for kind, takes := range map[string]bool{"dlna": true, "roku": false, "cec": false} {
		if got := webKind(kind).Cast; got != takes {
			t.Errorf("the phone's page: a %s takes a cast: %t", kind, got)
		}
	}
	setupBox(t, "default = 'box'\n[tv.box]\nkind = 'roku'\nhost = '127.0.0.9'\n")
	if code, _, errs, _ := runBeam(t, "present", "box", t.TempDir()); code != 2 || !strings.Contains(errs, "this TV cannot receive a photo presentation") {
		t.Errorf("photos for a Roku: %d, %q", code, errs)
	}
}
