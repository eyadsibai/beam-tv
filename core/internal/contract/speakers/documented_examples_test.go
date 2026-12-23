//go:build linux || darwin

package speakers

import "testing"

func TestDocsExampleSpeakerOnlyAndVolumeAlias(t *testing.T) {
	h := newSpeakers(t)
	h.ConfigTOML(speakerTable("kitchen", "sonos", loopback))
	h.ok("25\n", "volume")
	h.ok("", "-s", "kitchen", "volume", "20")
	want(t, "volume alias set", h.sonos.State().Volume, 20)
	h.ok("", "volume", "up")
	want(t, "volume alias up", h.sonos.State().Volume, 25)
	h.ok("", "volume", "down")
	want(t, "volume alias down", h.sonos.State().Volume, 20)
	h.ok("", "-s", "kitchen", "vol", "20")
	h.ok("", "-s", "kitchen", "mute")
	want(t, "direct speaker muted", h.sonos.State().Muted, true)
	h.ok("", "-s", "kitchen", "unmute")
	want(t, "direct speaker unmuted", h.sonos.State().Muted, false)
}
