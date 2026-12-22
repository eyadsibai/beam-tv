//go:build linux || darwin

package speakers

import (
	"os"
	"testing"
)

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

func TestVolumeLimitsAppUsesLinkedPhysicalOutput(t *testing.T) {
	h := newHome(t)
	h.configured("arc", h.speakerLines(), speakerCaps, `
[volume_limits.tv.living]
app_startup={netflix=20,amazon=30}
`)
	h.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
	if got := h.sonosVolume(); got != 20 {
		t.Fatalf("startup level = %d", got)
	}
	if got := tvState(h).Volume; got != 12 {
		t.Fatalf("changed TV instead of its speaker: %d", got)
	}
	h.Beam("app", "prime").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	if got := tvState(h).App; got != "netflix" {
		t.Fatalf("launched despite speaker refusal: %s", got)
	}
}

func TestVolumeLimitsSonosGroupAndDelegation(t *testing.T) {
	t.Parallel()
	h, member, coordinator := groupedSonos(t)
	fixture := &home{Home: h, t: t, sonos: member}
	fixture.installSoco(socoSays{Do: "ran"})
	h.Beam("sonos", "group_volume", "80").Want(0, "ran\n", "")
	h.ConfigTOML(`
[speaker.member]
kind="sonos"
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.speaker.member]
quiet_hours=[{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`)
	for _, args := range [][]string{{"group_volume", "80"}, {"group_mute", "off"}, {"list_queue", ":", "group_volume", "80"}} {
		r := h.Beam(append([]string{"sonos"}, args...)...)
		r.Want(1, "", "beam: volume limits are configured for Sonos; can't safely delegate this command to soco-cli\n")
	}
	for _, args := range [][]string{{"list_queue"}, {"list_queue", "1"}, {"group_volume"}, {"group_mute"}} {
		h.Beam(append([]string{"sonos"}, args...)...).Want(0, "ran\n", "")
	}
	h.Beam("sonos", "volume", "20").Want(0, "", "")
	if member.State().Volume != 20 || coordinator.State().Volume != 25 {
		t.Fatal("native room volume went to the group coordinator")
	}
	h.Beam("sonos", "volume", "30").Want(1, "", "sonos: volume limit is 20 right now\n")
	h.Beam("sonos", "pause").Want(0, "", "")
	if coordinator.State().Playback != "PAUSED_PLAYBACK" {
		t.Fatal("transport no longer goes to coordinator")
	}
}

func TestVolumeLimitsHostOnlySonos(t *testing.T) {
	t.Parallel()
	h, member, _ := groupedSonos(t)
	fixture := &home{Home: h, t: t, sonos: member}
	fixture.installSoco(socoSays{Do: "ran"})
	h.ConfigTOML(`[speaker.member]
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.speaker.member]
quiet_hours=[{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`)
	h.Beam("-s", "member", "sonos", "group_volume", "80").Want(1, "", "beam: volume limits are configured for Sonos; can't safely delegate this command to soco-cli\n")
	h.Beam("-s", "member", "sonos", "volume", "30").Want(1, "", "sonos: volume limit is 20 right now\n")
	if got := member.State().Volume; got != 25 {
		t.Fatalf("host-only speaker changed to %d", got)
	}
}

func TestVolumeLimitsAppRefusesRoundedSpeakerStartup(t *testing.T) {
	h := newHome(t)
	h.configured("study", h.speakerLines(), speakerCaps, `
[volume_limits.tv.living]
app_startup={netflix=20}
`)
	set(t, h.mc, to{"zones": to{"main": to{"min": 0, "max": 6, "step": 1, "volume": 0, "mute": false}}})
	h.Beam("app", "netflix").WantMatch(1, "^$", ".*can't set app startup volume to 20.*\n")
	if app := tvState(h).App; app == "netflix" {
		t.Fatal("launched at rounded speaker level")
	}
}

func TestVolumePolicySpeakerLockUnavailable(t *testing.T) {
	h := newHome(t)
	h.configured("arc", h.speakerLines(), speakerCaps)
	if err := os.MkdirAll(h.Path("state/beam/volume-policy.lock"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, speaker := range []string{"arc", "den", "study"} {
		if speaker == "study" {
			h.Beam("-s", speaker, "vol", "down").WantMatch(1, "^$", ".*volume policy lock.*\n")
		} else {
			h.Beam("-s", speaker, "vol", "down").Want(0, "", "")
		}
		h.Beam("-s", speaker, "mute").Want(0, "", "")
		h.Beam("-s", speaker, "unmute").WantMatch(1, "^$", ".*volume policy lock.*\n")
		h.Beam("-s", speaker, "vol", "up").WantMatch(1, "^$", ".*volume policy lock.*\n")
	}
	heosLevel, heosMuted := h.heosVolume()
	if h.sonosVolume() != 20 || !h.sonos.State().Muted || heosLevel != 25 || !heosMuted || !h.zone("main").Mute || h.zone("main").Volume != 80 {
		t.Fatalf("safe speaker writes missing or unsafe writes reached speaker: sonos=%d/%t HEOS=%d/%t MusicCast=%+v", h.sonosVolume(), h.sonos.State().Muted, heosLevel, heosMuted, h.zone("main"))
	}
	h.tvUntouched()
}
