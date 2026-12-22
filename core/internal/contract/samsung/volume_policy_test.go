//go:build linux || darwin

package samsung

import "testing"

func TestVolumePolicySamsung(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("default='living'\n[tv.living]\nkind='samsung'\nhost='" + h.host + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	h.Beam("vol", "26").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.Beam("vol", "25").Want(0, "", "")
	h.Beam("vol", "up").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.Beam("key", "KEY_VOLUP").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.Beam("key", "--hold", "300ms", "VOLUMEUP").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.wantKeys()
	if got := h.state().Volume; got != 25 {
		t.Fatalf("volume = %d", got)
	}
	h.sim.Set(to{"volume": 40, "muted": true})
	h.Beam("unmute").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	if !h.state().Muted {
		t.Fatal("unmuted above cap")
	}
	h.Beam("vol", "down").Want(0, "", "")
	h.wantKeys("KEY_VOLDOWN")
}

func TestVolumePolicySamsungInvalidLevel(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"volume": 101, "muted": true})
	// Preserve the old display projection with no policy.
	h.Beam("vol").Want(0, "100\n", "")
	h.ConfigTOML("default='living'\n[tv.living]\nkind='samsung'\nhost='" + h.host + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=100},{from="12:00",to="00:00",max=100}]
`)
	h.Beam("unmute").WantMatch(1, "^$", ".*without a known level.*\n")
	if !h.state().Muted {
		t.Fatal("invalid level allowed unmute")
	}
}
