//go:build linux || darwin

package samsung

import (
	"testing"
)

const savedShows = "[show.night]\nservice='Shahid'\nid='movie-122'\n[show.film]\nservice='Plex'\nid='a_film'\n[show.clip]\nservice='YouTube'\nid='" + video + "'\n"

// The button of an app wakes a Samsung that's off. So does the button of a show, whichever app it's in.
func TestShowOnASamsungThatIsOff(t *testing.T) {
	h := newTV(t)
	h.File(config, h.read(config)+savedShows, 0o600)
	h.Beam("status") // saves the TV's MAC address, to wake it by
	h.sim.Set(to{"apps": [][]any{{"tv.player", "Shahid", 2}, {"3201512006963", "Plex", 2}}})
	for _, name := range []string{"film", "night", "clip"} {
		h.sim.Set(to{"power": "standby"})
		p := h.with(noWOL).Start("show", name)
		p.CloseInput()
		const waking = "the TV is off: turning it on\n"
		h.Until("the wake notice for "+name, func() bool { return p.Out() == waking || p.Ended() })
		h.sim.Set(to{"power": "on"})
		if r := p.Wait(); r.Code != 0 || len(r.Out) < len(waking) || r.Out[:len(waking)] != waking {
			t.Errorf("%s: exit %d, %q %q", name, r.Code, r.Out, r.Err)
		}
	}
}

// With Plex gone from the TV, its show doesn't open another app with the word in its name.
func TestShowOnASamsungNeverOpensAnotherApp(t *testing.T) {
	h := newTV(t)
	h.File(config, h.read(config)+savedShows, 0o600)
	h.sim.Set(to{"apps": [][]any{{"tv.dash", "Plex Dash", 2}}})
	r := h.Beam("show", "film")
	if r.Code == 0 {
		t.Errorf("exit 0: %q", r.Out)
	}
	h.wantLaunches()
}

func TestShowOfYouTubeOnASamsungHasTheStartupVolume(t *testing.T) {
	h := newTV(t)
	h.File(config, h.read(config)+savedShows+"[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.living]\napp_startup={\"111299001912\"=20}\n", 0o600)
	h.sim.Set(to{"volume": 45})
	h.Beam("show", "clip").Want(0, "", "")
	h.wantLaunches(playsVideo)
	if v := h.state().Volume; v != 20 {
		t.Errorf("volume %d, want 20", v)
	}
}
