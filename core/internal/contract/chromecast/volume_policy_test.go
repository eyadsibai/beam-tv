//go:build linux || darwin

package chromecast

import "testing"

func TestVolumePolicyChromecast(t *testing.T) {
	h := newCast(t)
	h.ConfigTOML("default='kitchen'\n[tv.kitchen]\nkind='chromecast'\nhost='" + h.sim.Host() + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.kitchen]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	h.Beam("vol", "26").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.wantVolume(30, false)
	h.Beam("vol", "down").Want(0, "25\n", "")
	h.Beam("vol", "up").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.wantVolume(25, false)
	h.sim.Set(map[string]any{"volume": 35, "muted": true})
	h.Beam("unmute").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.wantVolume(35, true)
}
