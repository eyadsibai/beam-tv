//go:build linux || darwin

package androidtv

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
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
	p.send("key KEYCODE_VOLUME_UP", "key VOLUMEUP", "key VOLUMEUP", "key LEFT")
	h.Until("following safe key", func() bool { return len(h.keys()) > 0 })
	h.wantKeys("DPAD_LEFT")
	if got := p.finish(); strings.Count(got, "volume limit is 25 right now") != 3 {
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
	if err := os.MkdirAll(h.Path("state/beam", (device.AudioTarget{Output: "tv", Info: device.Info{Kind: "androidtv", Host: h.host}}).PolicyLockNames(t.Context())[0]), 0700); err != nil {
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
	if err := os.MkdirAll(h.Path("state/beam", (device.AudioTarget{Output: "tv", Info: device.Info{Kind: "androidtv", Host: h.host}}).PolicyLockNames(t.Context())[0]), 0700); err != nil {
		t.Fatal(err)
	}
	h.Beam("mute").WantMatch(1, "^$", ".*volume policy lock.*\n")
	h.wantKeys()
}

func TestVolumePolicyAndroidPipeKeepsLastGoodSettingsWithoutExtraConnection(t *testing.T) {
	const invalid = "[volume_limits\nsecret = 'fixture-private-value'"
	const warning = "androidtv pipe: config.toml could not be read; using last valid volume settings\n"
	h := newTV(t)
	p := h.started()
	connections := h.state().Connections
	h.ConfigTOML(invalid)
	p.send("key MUTE", "key LEFT")
	h.Until("pipe continues after invalid settings", func() bool { return len(h.keys()) >= 2 || p.Ended() })
	h.wantKeys("VOLUME_MUTE", "DPAD_LEFT")
	if p.Ended() {
		t.Errorf("old no-policy command failed: %s", p.Err())
	}
	p.send("key VOLUMEDOWN", "key UP")
	h.Until("another key during the same invalid edit", func() bool { return len(h.keys()) >= 4 || p.Ended() })
	h.wantKeys("VOLUME_MUTE", "DPAD_LEFT", "VOLUME_DOWN", "DPAD_UP")
	if got := h.state().Connections; got != connections {
		t.Errorf("no-policy mute opened another connection: %d, want %d", got, connections)
	}
	valid := "default='living'\n" + h.table("living", line{}) + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`
	h.ConfigTOML(valid)
	p.send("key VOLUMEUP", "key RIGHT")
	h.Until("new cap applied", func() bool {
		return len(h.keys()) >= 5 && strings.Contains(p.Err(), "volume limit is 20 right now") || p.Ended()
	})
	h.wantKeys("VOLUME_MUTE", "DPAD_LEFT", "VOLUME_DOWN", "DPAD_UP", "DPAD_RIGHT")
	if !strings.Contains(p.Err(), "volume limit is 20 right now") {
		t.Errorf("new cap wasn't applied: %s", p.Err())
	}
	h.ConfigTOML(invalid)
	p.send("key VOLUMEUP", "key HOME")
	h.Until("last valid rule remains effective", func() bool {
		return len(h.keys()) >= 6 && strings.Count(p.Err(), "volume limit is 20 right now") >= 2 || p.Ended()
	})
	h.wantKeys("VOLUME_MUTE", "DPAD_LEFT", "VOLUME_DOWN", "DPAD_UP", "DPAD_RIGHT", "HOME")
	if p.Ended() {
		t.Fatalf("pipe ended after invalid settings: %s", p.Err())
	}
	if strings.Count(p.Err(), "volume limit is 20 right now") != 2 {
		t.Errorf("want both cap refusals: %s", p.Err())
	}
	const refusal = "androidtv pipe: key: volume limit is 20 right now; this output has no safely bounded volume increase\n"
	if got, want := p.finish(), warning+refusal+warning+refusal; got != want {
		t.Errorf("stderr: %q, want %q", got, want)
	}
}
