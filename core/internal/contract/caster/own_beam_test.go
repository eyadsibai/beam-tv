//go:build linux || darwin

package caster

import "testing"

// Another beam first on the PATH, an older one that can't read these settings, say, isn't
// asked for the TV's address or for the videos: the caster runs the program it is (#685).
func TestTheCasterRunsItsOwnBeamNotThePathsFirst(t *testing.T) {
	f := newFixture(t)
	f.Home = f.Home.Without("BEAM_SELF")
	f.Stub("beam", `printf '%s\n' "$*" >> "$HOME/other-beam-runs"; echo "beam: another rimokon" >&2; exit 1`)
	f.File("film.mp4", "video", 0o600)
	f.play(f.Path("film.mp4"))
	f.cast("videos").Want(0, "[]\n", "")
	if runs := f.read("other-beam-runs"); runs != "" {
		t.Errorf("it ran the PATH's first beam: %q", runs)
	}
}
