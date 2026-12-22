//go:build linux || darwin

package speakers

import "testing"

const speakerCaps = `
[volume_limits]
timezone="UTC"
[volume_limits.speaker.arc]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
[volume_limits.speaker.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
[volume_limits.speaker.study]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`

func TestVolumeLimitsLinkedSonosAndDirectCommands(t *testing.T) {
	h := newHome(t)
	h.configured("arc", h.speakerLines(), speakerCaps)
	for _, args := range [][]string{{"vol", "40"}, {"-s", "arc", "vol", "up"}, {"sonos", "volume", "40"}, {"sonos", "relative_volume", "+5"}} {
		h.Beam(args...).WantMatch(1, "^$", ".*volume limit is 25 right now\n")
		if v := h.sonosVolume(); v != 25 {
			t.Fatalf("denied %v changed volume to %d", args, v)
		}
	}
	h.ok("", "vol", "down")
	h.ok("", "sonos", "relative_volume", "+5")
	if v := h.sonosVolume(); v != 25 {
		t.Fatalf("safe volume changes ended at %d, want 25", v)
	}
	set(t, h.sonos, to{"volume": 40, "muted": true})
	h.Beam("unmute").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	if !h.sonos.State().Muted {
		t.Fatal("unmuted above the cap")
	}
	h.ok("", "vol", "down")
	h.ok("", "mute")
	if h.sonosVolume() != 35 || !h.sonos.State().Muted {
		t.Fatal("down/mute must work above the cap")
	}
	h.tvUntouched()
}

func TestVolumeLimitsHEOSAndMusicCastSeparateZone(t *testing.T) {
	h := newHome(t)
	h.configured("den", h.speakerLines(), speakerCaps)
	h.Beam("vol", "40").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.Beam("-s", "den", "vol", "up").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	if v, _ := h.heosVolume(); v != 30 {
		t.Fatalf("HEOS changed to %d", v)
	}
	h.ok("", "vol", "down")
	h.ok("", "unmute")
	if v, _ := h.heosVolume(); v != 25 {
		t.Fatalf("HEOS down = %d", v)
	}
	h.Beam("-s", "study", "vol", "40").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.ok("", "-s", "study", "vol", "20")
	h.Beam("-s", "study", "vol", "up").WantMatch(0, "", "")
	h.ok("", "-s", "upstairs", "vol", "40")
	h.tvUntouched()
}

func TestVolumeLimitsMusicCastRounding(t *testing.T) {
	h := newHome(t)
	h.configured("study", h.speakerLines(), speakerCaps)
	set(t, h.mc, to{"zones": to{"main": to{"min": 0, "max": 3, "step": 1, "volume": 0, "mute": false}}})
	h.Beam("vol", "25").Want(1, "", "speaker: volume limit is 25 right now; this output would round the requested level above it\n")
	if got := h.zone("main").Volume; got != 0 {
		t.Fatalf("rounded level changed to %d", got)
	}
}
