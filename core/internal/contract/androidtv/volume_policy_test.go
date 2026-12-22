//go:build linux || darwin

package androidtv

import (
	"os"
	"strings"
	"testing"
)

func TestVolumePolicyAndroid(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("default='living'\n" + h.table("living", line{}) + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	for _, args := range [][]string{{"vol", "26"}, {"vol", "up"}, {"key", "KEYCODE_VOLUME_UP"}, {"key", "VOLUMEUP"}} {
		h.Beam(args...).WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	}
	h.wantKeys()
	h.Beam("vol", "down").Want(0, "", "")
	h.wantKeys("VOLUME_DOWN")
	h.sim.Set(to{"volume": nil})
	h.Beam("unmute").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.Beam("vol", "up").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
}

func TestVolumePolicyAndroidAppStartup(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("default='living'\n" + h.table("living", line{}) + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
app_startup={"com.netflix.ninja"=30,"com.plexapp.android"=25}
`)
	h.Beam("app", "Netflix").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.wantLaunches()
	h.Beam("app", "plex").Want(0, "", "")
	h.wantLaunches(market + "com.plexapp.android")
}

func TestVolumePolicyAndroidPipe(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("default='living'\n" + h.table("living", line{}) + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	p := h.started()
	p.send("key KEYCODE_VOLUME_UP", "key LEFT")
	h.Until("following safe key", func() bool { return len(h.keys()) > 0 })
	h.wantKeys("DPAD_LEFT")
	if got := p.finish(); !strings.Contains(got, "volume limit is 25 right now") {
		t.Fatalf("pipe refusal = %q", got)
	}
}

func TestVolumePolicyAndroidMuteConfirmation(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("default='living'\n" + h.table("living", line{}) + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`)
	h.sim.Set(to{"refuse_keys": true, "muted": false})
	h.Beam("mute").WantMatch(1, "^$", "(?s).*TV didn't confirm the mute state.*\n")
	if h.state().Muted {
		t.Fatal("refused mute changed state")
	}
	h.sim.Set(to{"refuse_keys": false})
	h.Beam("mute").Want(0, "", "")
	if !h.state().Muted {
		t.Fatal("safe mute above cap failed")
	}
	h.Beam("unmute").WantMatch(1, "^$", ".*volume limit is 20 right now.*\n")
	if !h.state().Muted {
		t.Fatal("unsafe unmute changed state")
	}
}

func TestVolumePolicyAndroidUnavailableLock(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("default='living'\n" + h.table("living", line{}) + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	if err := os.MkdirAll(h.Path("state/beam/volume-policy.lock"), 0700); err != nil {
		t.Fatal(err)
	}
	h.Beam("vol", "down").Want(0, "", "")
	for _, args := range [][]string{{"vol", "up"}, {"unmute"}, {"mute"}, {"key", "MUTE"}} {
		h.Beam(args...).WantMatch(1, "^$", ".*volume policy lock.*\n")
	}
	h.wantKeys("VOLUME_DOWN")
}

func TestVolumePolicyAndroidUnrelatedRulesStillNeedLockForMute(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("default='living'\n" + h.table("living", line{}) + `
[tv.other]
kind="cec"
host="auto"
[volume_limits]
timezone="UTC"
[volume_limits.tv.other]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	if err := os.MkdirAll(h.Path("state/beam/volume-policy.lock"), 0700); err != nil {
		t.Fatal(err)
	}
	h.Beam("mute").WantMatch(1, "^$", ".*volume policy lock.*\n")
	h.wantKeys()
}
