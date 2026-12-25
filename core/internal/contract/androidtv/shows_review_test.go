//go:build linux || darwin

package androidtv

import "testing"

const clip = "[show.clip]\nservice='YouTube'\nid='dQw4w9WgXcQ'\n"

// Network debugging is off after many a restart of the TV. The remote opens a title just as well.
func TestShowWithoutADBStillOpensByTheRemote(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"devstate": "unauthorized", "serial": h.serial()})
	h.File("config/beam/config.toml", h.read("config/beam/config.toml")+clip, 0o600)
	h.Beam("app", "netflix").Want(0, "", "")
	h.sim.Set(to{"clear": true})
	r := h.Beam("show", "clip")
	if r.Code != 0 {
		t.Errorf("exit %d: %s", r.Code, r.Err)
	}
	h.wantLaunches("https://www.youtube.com/watch?v=dQw4w9WgXcQ")
}
