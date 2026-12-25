//go:build linux

package status

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// Turning an LG on first looks whether only its screen is off, which takes the key. A key the TV has
// refused isn't shown for that either (#884).
func TestTurningOnDoesntShowARefusedKey(t *testing.T) {
	t.Parallel()
	f := forgets(t, "lg", to{})
	f.ConfigTOML("default='living'\n[tv.living]\nkind='lg'\nhost='" + f.host + "'\nmac='" + lg.DefaultMAC + "'\n")
	f.run(-1, "tv", "key", "UP") // the TV refuses it
	before := f.asked()
	f.With("BEAM_NO_PAIRING=1").Beam("on") // a media player, or the phone's page
	if n := f.asked() - before; n != 0 {
		t.Errorf("turned on by itself: the TV asked %d times", n)
	}
	// nor for a person: this look hangs up at once, so nobody could say yes to it
	if n, _ := f.run(-1, "on"); n != 0 {
		t.Errorf("turned on by a person: the TV asked %d times", n)
	}
}

// What a TV said to its key goes with the TV.
func TestForgettingATVForgetsWhatItSaid(t *testing.T) {
	for _, kind := range []string{"lg", "samsung"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := forgets(t, kind, to{})
			f.run(-1, "tv", "key", "UP")
			keys := f.Path("config/beam/keys")
			if notes, _ := filepath.Glob(filepath.Join(keys, "living.*.said")); len(notes) != 1 {
				t.Fatalf("notes: %q", notes)
			}
			f.run(0, "forget", "living")
			if left, _ := os.ReadDir(keys); len(left) != 0 {
				t.Errorf("left: %v", left)
			}
		})
	}
}
