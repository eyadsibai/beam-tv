//go:build linux

package cec

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestVolumePolicyCEC(t *testing.T) {
	h := newTV(t, "auto")
	h.ConfigTOML("default='desk'\n[tv.desk]\nkind='cec'\nhost='auto'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.desk]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	for _, args := range [][]string{{"vol", "26"}, {"vol", "up"}, {"key", "VOLUMEUP"}, {"key", "0x41"}} {
		h.With(audio20).Beam(args...).WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	}
	if slices.Contains(h.sent(), "volup") {
		t.Fatal("volume up reached the adapter")
	}
	h.With(audio20).Beam("vol", "down").Want(0, "", "")
	if !slices.Contains(h.sent(), "voldown") {
		t.Fatal("safe down did not reach adapter")
	}
}

func TestVolumePolicyCECAdapterOverride(t *testing.T) {
	h := newTV(t, "/dev/cec0")
	h.ConfigTOML(`
default="desk"
[tv.desk]
kind="cec"
host="/dev/cec0"
[tv.other]
kind="cec"
host="/dev/cec1"
[volume_limits]
timezone="UTC"
[volume_limits.tv.desk]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
[volume_limits.tv.other]
quiet_hours=[{from="00:00",to="12:00",max=10},{from="12:00",to="00:00",max=10}]
`)
	h.With(audio20, "CECTV_ADAPTER=/dev/cec1").Beam("vol", "20").WantMatch(1, "^$", ".*volume limit is 10 right now.*\n")
	h.With(audio20).Beam("vol", "20").Want(0, "20\n", "")
}

func TestVolumePolicyCECRawMuteDoesNotUseAVRState(t *testing.T) {
	h := newTV(t, "auto")
	h.ConfigTOML(`default="desk"
[tv.desk]
kind="cec"
host="auto"
[volume_limits]
timezone="UTC"
[volume_limits.tv.desk]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	for _, key := range []string{"0x43", "0x66", "MUTEOFF"} {
		h.With(audio20).Beam("key", key).WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	}
	h.With(audio20).Beam("key", "0x65").Want(0, "", "")
	for _, sent := range h.sent() {
		if sent == "mute" || strings.HasSuffix(sent, ":44:43") || strings.HasSuffix(sent, ":44:66") {
			t.Fatalf("raw TV key misrouted or unsafe: %q", sent)
		}
	}
	if !slices.Contains(h.sent(), "tx 40:44:65") {
		t.Fatalf("explicit TV mute not sent: %v", h.sent())
	}
}

func TestVolumePolicyCECLockUnavailable(t *testing.T) {
	h := newTV(t, "auto")
	h.ConfigTOML(`default="desk"
[tv.desk]
kind="cec"
host="auto"
[volume_limits]
timezone="UTC"
[volume_limits.tv.desk]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	if err := os.MkdirAll(h.Path("state/beam", (device.AudioTarget{Output: "tv", Info: device.Info{Kind: "cec", Host: "auto"}, Channel: "0"}).PolicyLockNames(t.Context())[0]), 0700); err != nil {
		t.Fatal(err)
	}
	h.With(audio20).Beam("vol", "down").Want(0, "", "")
	h.Beam("mute").Want(0, "", "")
	h.With(audio20).Beam("mute").WantMatch(1, "^$", ".*volume policy lock.*\n")
	h.With(audio20).Beam("unmute").WantMatch(1, "^$", ".*volume policy lock.*\n")
	h.With(audio20).Beam("key", "MUTE").WantMatch(1, "^$", ".*volume policy lock.*\n")
	sent := h.sent()
	if !slices.Contains(sent, "voldown") || !slices.Contains(sent, "tx 40:44:65") || slices.Contains(sent, "mute") {
		t.Fatalf("wrong mute/down writes: %v", sent)
	}
}

// The remote's window is a pipe held open: it keeps its limits while the config is being saved
// (#752), and says once that it does.
func TestVolumePolicyCECPipeKeepsItsLimitWhileTheConfigIsSaved(t *testing.T) {
	for _, how := range []string{"missing", "empty"} {
		t.Run(how, func(t *testing.T) {
			h := newTV(t, "auto")
			h.ConfigTOML(`default="desk"
[tv.desk]
kind="cec"
host="auto"
[volume_limits]
timezone="UTC"
[volume_limits.tv.desk]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
			p := h.With(audio20).Start("pipe")
			h.Until("the pipe to be ready", func() bool { return strings.Contains(p.Out(), ready) || p.Ended() })
			h.ConfigTOML("")
			if how == "missing" {
				if err := os.Remove(h.Path("config/beam/config.toml")); err != nil {
					t.Fatal(err)
				}
			}
			p.Write("key VOLUMEUP\nkey VOLUMEUP\nkey up\n")
			p.CloseInput()
			p.Wait().Want(0, active+ready, "cectv pipe: config.toml could not be read; using last valid volume settings\n"+
				strings.Repeat("cectv pipe: key: volume limit is 25 right now, and the volume is 20; turning it up with a volume key needs at least 10 below the limit\n", 2))
			if sent := h.sent(); slices.Contains(sent, "volup") || !slices.Contains(sent, press("01")[0]) {
				t.Errorf("cec-client was sent %q", sent)
			}
		})
	}
}

// Within a limit the audio system is turned up a press at a time, by what it says after each (#789).
func TestVolumePolicyCECTurnsUpWithinTheLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     []string
		args    []string
		code    int
		said    string // on stdout, or in stderr's one line with code 1
		presses int
	}{
		{"up", []string{"CEC_STUB_VOL_STEP=1"}, []string{"vol", "up"}, 0, "", 1},
		{"a level, steps of 1", []string{"CEC_STUB_VOL_STEP=1"}, []string{"vol", "24"}, 0, "24\n", 4},
		{"the limit, steps of 2", []string{"CEC_STUB_VOL_STEP=2"}, []string{"vol", "50"}, 0, "48\n", 14},
		{"each level on the way", []string{"CEC_STUB_VOL_STEP=3", "CEC_STUB_VOL_GLIDE=1"}, []string{"vol", "50"}, 0, "47\n", 9},
		{"a press goes too far", []string{"CEC_STUB_VOL_STEP=11"}, []string{"vol", "50"}, 1, "from 20 to 31, further than the 10 allowed for", 1},
		{"no change", []string{"CEC_STUB_VOL_STEP=0"}, []string{"vol", "50"}, 1, "no louder level was reported in time", 1},
		{"the TV's own key", nil, []string{"key", "0x41"}, 1, "without a known level", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t, "auto")
			h.ConfigTOML("default='desk'\n[tv.desk]\nkind='cec'\nhost='auto'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.desk]
quiet_hours=[{from="00:00",to="12:00",max=50},{from="12:00",to="00:00",max=50}]
`)
			r := h.With(append([]string{audio20}, tc.env...)...).Beam(tc.args...)
			if tc.code == 0 {
				r.Want(0, tc.said, "")
			} else {
				r.WantMatch(1, "^$", ".*"+tc.said+".*\n")
			}
			n := 0
			for _, s := range h.sent() {
				if s == "volup" {
					n++
				}
			}
			if n != tc.presses {
				t.Errorf("volume up was pressed %d times, want %d", n, tc.presses)
			}
		})
	}
}
