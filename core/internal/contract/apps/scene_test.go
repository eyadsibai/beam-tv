//go:build linux || darwin

package apps

// Bash-only (goes with the bash beam, #353). A scene's beam apps, beam videos and beam youtube search are beam-core's, whatever the TV
// or none: with a beam-core older than the one that has them, the scene stops before its first
// line, says why, and runs nothing (test_beam.py's CoreApiTests has the rest of the numbers).

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestScene_ABeamCoreWithoutThemStopsTheScene(t *testing.T) {
	t.Parallel()
	if contract.InGo() {
		// Bash-only: the bash beam's own scenes (BEAM_NO_CORE=1) and their core_for gate. In Go a
		// scene is beam-core's (#335). This goes with the bash beam (#353).
		t.Skip("the bash beam's scenes alone (BEAM_IMPL=python)")
	}
	for _, conf := range []string{`BEAM_TV_den="lg ` + lgOff + `"`, `BEAM_TV_box="dlna ` + boxHost + `"`, ""} {
		h := contract.New(t)
		h.Config(conf)
		must(t, os.Mkdir(h.Path("config", "beam", "scenes"), 0o700))
		older := h.Path("install/bin/beam-core")
		h.File("install/bin/beam-core", "#!/bin/sh\n[ \"$1\" != --api ] || { echo 15; exit; }\necho \"$*\" >>'"+h.Path("ran")+"'\n", 0o755)
		lines := []string{"apps", "apps --json", "apps --refresh", "videos", "youtube search", "youtube search cats"}
		if strings.Contains(conf, "den") {
			lines = append(lines, "-t den apps")
		}
		for _, line := range lines {
			h.File("config/beam/scenes/movie", "tvs\n"+line+"\n", 0o600)
			r := h.Beam("movie")
			rest := strings.Count(r.Err, "is from a different Beam")
			var said []string
			for _, l := range strings.SplitAfter(r.Err, "\n") {
				if !strings.Contains(l, "is from a different Beam") {
					said = append(said, l)
				}
			}
			want := "beam: beam apps, videos and a YouTube search need a newer beam-core (" + older + " offers 15, they need 16); " +
				"rebuild beam-core: ./install.sh in the checkout (it needs Go), or update Beam's package\n"
			if r.Code != 1 || r.Out != "" || rest != 1 || strings.Join(said, "") != want {
				t.Errorf("%s, scene %q: exit %d, stdout %q, stderr %q", conf, line, r.Code, r.Out, r.Err)
			}
			if ran, err := os.ReadFile(h.Path("ran")); err == nil {
				t.Errorf("%s, scene %q: beam-core ran %q", conf, line, ran)
				os.Remove(h.Path("ran"))
			}
		}
	}
}
