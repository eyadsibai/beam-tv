//go:build linux || darwin

package lg

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

const postWakeRefusal = "19 Invalid Parameters requested"
const postWakeHDMI = "com.webos.app.hdmi1"

// A webOS TV can answer power, app and volume reads as Active while its
// audio writes are refused. wait-tv promises an answer, so the successful
// read must not be taken as evidence that a volume change was accepted.
func TestPostWakeAudioReadsBeforeWrites(t *testing.T) {
	for _, quickStart := range []bool{false, true} {
		name := "cold wake"
		if quickStart {
			name = "quick start"
		}
		t.Run(name, func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(to{"power": "off", "quick_start": quickStart, "app": postWakeHDMI})
			if quickStart {
				h.wantPower("Active Standby")
			} else {
				h.wantPower("off")
			}
			// The simulator's explicit on transition calls its wake path.
			// No packet outside the sealed test home is required, and the
			// persistent refusal cannot disappear due to test scheduling.
			h.sim.Set(to{"power": "on", "errors": to{
				"ssap://audio/setVolume":  postWakeRefusal,
				"ssap://audio/volumeUp":   postWakeRefusal,
				"ssap://audio/volumeDown": postWakeRefusal,
				"ssap://audio/setMute":    postWakeRefusal,
			}})
			h.wantPower("Active")
			h.Beam("wait-tv", "1").Want(0, "waiting for the TV (up to 1s)...\n", "")
			h.Beam("status").Want(0, "power:   Active\napp:     "+postWakeHDMI+"\nvolume:  12 \n", "")
			h.Beam("vol").Want(0, "volume:  12 \n", "")
			for _, args := range [][]string{{"vol", "20"}, {"vol", "up"}, {"vol", "down"}, {"mute"}} {
				h.Beam(args...).Want(1, "", "lgtv: "+args[0]+" failed: "+postWakeRefusal+"\n")
				h.wantVolume(12, false)
			}
			h.sim.Set(to{"muted": true})
			h.Beam("unmute").Want(1, "", "lgtv: unmute failed: "+postWakeRefusal+"\n")
			h.wantVolume(12, true)
			// This is still the same HDMI input. A new command is only
			// issued after the fixture explicitly makes audio writable.
			// An actual TV need not become ready or accept that command.
			h.sim.Set(to{"errors": to{}})
			h.Beam("vol", "20").Want(0, "", "")
			h.Beam("vol", "up").Want(0, "", "")
			h.wantVolume(21, true)
			h.Beam("vol", "down").Want(0, "", "")
			h.Beam("unmute").Want(0, "", "")
			h.wantVolume(20, false)
			h.Beam("mute").Want(0, "", "")
			h.wantVolume(20, true)
			if got := h.state(); got.Power != "Active" || got.App != postWakeHDMI {
				t.Errorf("the input or power changed during the audio test: %s %s", got.Power, got.App)
			}
		})
	}
}

// A refused *read* is different. The power line is still Active, while
// the status command's full-status reachability flag is false. wait-tv
// must not report the incomplete set of reads as a successful answer.
func TestPostWakeAudioReadRefusalKeepsKnownPower(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "off", "app": postWakeHDMI})
	h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/getVolume": postWakeRefusal}})
	result := h.Beam("status", "--json")
	if result.Code != 0 || result.Err != "" {
		t.Fatalf("status --json: exit %d, %s", result.Code, result.Err)
	}
	var status struct {
		TV struct {
			Power     string `json:"power"`
			App       string `json:"app"`
			Reachable *bool  `json:"reachable"`
			On        *bool  `json:"on"`
			Volume    *int   `json:"volume"`
		} `json:"tv"`
	}
	if err := json.Unmarshal([]byte(result.Out), &status); err != nil {
		t.Fatal(err)
	}
	tv := status.TV
	if tv.Power != "Active" || tv.App != postWakeHDMI || tv.Reachable == nil || *tv.Reachable || tv.On == nil || *tv.On || tv.Volume != nil {
		t.Errorf("partial status: %s", result.Out)
	}
	h.Beam("wait-tv", "0").Want(1, "waiting for the TV (up to 0s)...\n", "beam: TV didn't come up within 0s\n")
	h.wantPower("Active")
	h.wantVolume(12, false)
	h.sim.Set(to{"errors": to{}})
	h.Beam("wait-tv", "1").Want(0, "waiting for the TV (up to 1s)...\n", "")
}

// Every command runs in a new Beam process. A successful wait-tv precedes
// the write-side readiness window, as in the directed hardware journey.
func TestPostWakeAudioRetriesTransientRefusal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		volume int
		muted  bool
	}{
		{"absolute", []string{"vol", "20"}, 20, true},
		{"relative", []string{"vol", "up"}, 13, true},
		{"mute", []string{"mute"}, 12, true},
		{"unmute", []string{"unmute"}, 12, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTVWithOptions(t, lg.Options{AudioWakeDelay: 3 * time.Second})
			h.withMAC()
			h.sim.Set(to{"power": "off", "app": postWakeHDMI, "muted": tc.name != "mute"})
			h.with(noWOL).Beam("on").Want(0, woken, "")
			h.sim.Set(to{"power": "on"})
			h.Beam("wait-tv", "1").Want(0, "waiting for the TV (up to 1s)...\n", "")
			h.Beam(tc.args...).Want(0, "", "")
			h.wantVolume(tc.volume, tc.muted)
		})
	}
}

// A mute the TV refused after its wake (code 19), replaced by a later unmute
// before its retry, wasn't taken: it says so and exits 1, and the unmute is the
// one the TV ends with (#625). Before, the mute exited 0 as though it had.
func TestPostWakeAudioSupersededMuteSaysSo(t *testing.T) {
	h := newTVWithOptions(t, lg.Options{AudioWakeDelay: 8 * time.Second})
	h.withMAC()
	h.sim.Set(to{"power": "off", "app": postWakeHDMI})
	h.with(noWOL).Beam("on").Want(0, woken, "")
	h.sim.Set(to{"power": "on"})
	h.Beam("wait-tv", "1").Want(0, "waiting for the TV (up to 1s)...\n", "")
	mute := h.with("LGTV_DEBUG=1").start("mute")
	// The mute has been refused once and waits to retry: only then is the unmute asked
	h.Until("beam mute to be refused and wait to retry", func() bool {
		return strings.Contains(mute.Err(), "audio isn't ready yet") || mute.Ended()
	})
	unmute := h.startAsked("unmute")
	r := mute.Wait()
	if r.Code != 1 || !strings.HasSuffix(r.Err, "\nlgtv: mute superseded by a later mute/unmute\n") || r.Out != "" {
		t.Errorf("superseded mute: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	unmute.Wait().Want(0, "", "")
	h.wantVolume(12, false)
}
