//go:build linux || darwin

package speakers

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	heosdriver "github.com/eyadsibai/rimokon/core/internal/drivers/heos"
	musiccastdriver "github.com/eyadsibai/rimokon/core/internal/drivers/musiccast"
)

// The HEOS driver also supports volume steps larger than the CLI's five points.
// Such steps read then set the volume, while the smaller ones use player/volume_*.
func TestDriverHEOSStepsPast10GetThenSet(t *testing.T) {
	h := newSpeakers(t)
	sp, err := heosdriver.New(device.SpeakerConfig{
		Kind: "heos", Host: loopback, Fields: map[string]string{"port": strconv.Itoa(h.heos.Port())},
	})
	must(t, err)
	for _, step := range []int{30, -2, -90} {
		must(t, sp.SetVolume(context.Background(), device.VolumeChange{Step: step}))
	}
	want(t, "calls", without(calls(h.heos)), []string{"heos://player/get_volume?pid=-1234",
		"heos://player/set_volume?pid=-1234&level=60", "heos://player/volume_down?pid=-1234&step=2",
		"heos://player/get_volume?pid=-1234", "heos://player/set_volume?pid=-1234&level=0"})
}

func TestDriverHEOSStatusAndPlayback(t *testing.T) {
	h := newSpeakers(t)
	set(t, h.heos, to{"play": "pause"})
	sp, err := heosdriver.New(device.SpeakerConfig{
		Kind: "heos", Host: loopback, Fields: map[string]string{"port": strconv.Itoa(h.heos.Port())},
	})
	must(t, err)
	ctx := context.Background()
	st, err := sp.Status(ctx)
	must(t, err)
	if st.Volume.Level != 30 || st.Volume.Muted || st.Playback != "PAUSED_PLAYBACK" {
		t.Errorf("HEOS status = %+v", st)
	}
	reader := sp.(device.SpeakerReader)
	play, err := reader.Playback(ctx)
	must(t, err)
	if play != "PAUSED_PLAYBACK" {
		t.Errorf("HEOS playback = %q", play)
	}
	muted, err := reader.Muted(ctx)
	must(t, err)
	if muted {
		t.Error("HEOS is muted")
	}
}

func TestDriverMusicCastStatus(t *testing.T) {
	h := newSpeakers(t)
	sp, err := musiccastdriver.New(device.SpeakerConfig{
		Kind: "musiccast", Host: loopback, Fields: map[string]string{"port": strconv.Itoa(h.mc.Port())},
	})
	must(t, err)
	ctx := context.Background()
	st, err := sp.Status(ctx)
	must(t, err)
	if st.Volume.Level != 50 || st.Volume.Muted || st.Playback != "" {
		t.Errorf("MusicCast status = %+v", st)
	}
	play, err := sp.(device.SpeakerReader).Playback(ctx)
	must(t, err)
	if play != "" {
		t.Errorf("MusicCast playback = %q", play)
	}
}

// beam status on a TV set up for casting only (dlna) that doesn't answer, with a speaker:
// the speaker's line alone.
func (h *home) box(speaker string) {
	h.t.Helper()
	h.ConfigTOML(strings.Join(append([]string{"default = 'box'", "[tv.box]\nkind = 'dlna'\nhost = '127.0.0.9'\nspeaker = '" + speaker + "'\n"}, h.speakerLines()...), "\n") + "\n")
}

// statusSpeaker is beam status --json's "speaker", as it is: every key and null.
func (h *home) statusSpeaker() map[string]any {
	h.t.Helper()
	r := h.Beam("status", "--json")
	r.WantMatch(0, anything, "")
	var s struct{ Speaker map[string]any }
	if err := json.Unmarshal([]byte(r.Out), &s); err != nil || s.Speaker == nil {
		h.t.Fatalf("beam status --json: no speaker (%v): %q", err, r.Out)
	}
	return s.Speaker
}

// asMap is the "speaker" object s, as statusSpeaker reads one.
func asMap(t *testing.T, s speakerJSON) map[string]any {
	t.Helper()
	b, err := json.Marshal(s)
	must(t, err)
	var m map[string]any
	must(t, json.Unmarshal(b, &m))
	return m
}

func TestCastingOnly_Status(t *testing.T) {
	h := newHome(t)
	for _, c := range []struct {
		speaker, kind, line string
		volume              int
		playback            string
	}{{"arc", "sonos", "sonos:   volume 25, PLAYING\n", 25, "PLAYING"},
		{"den", "heos", "heos:    volume 30, PLAYING\n", 30, "PLAYING"},
		{"study", "musiccast", "musiccast: volume 50\n", 50, ""},
		{"upstairs", "musiccast", "musiccast: volume 50\n", 50, ""}} {
		h.box(c.speaker)
		h.ok(c.line, "status")
		want(t, c.speaker, h.statusSpeaker(), asMap(t, speaker(c.speaker, c.kind, c.volume, false, c.playback)))
	}
}

func TestCastingOnly_ASpeakerThatDoesntAnswer(t *testing.T) {
	h := newHome(t)
	h.box("den")
	set(t, h.heos, to{"mode": "hangup"})
	h.ok("heos:    volume ?\n", "status")
	want(t, "den", h.statusSpeaker(), asMap(t, speaker("den", "heos", -1, false, "")))
	h.box("arc")
	set(t, h.sonos, to{"errors": to{"GetVolume": 501, "GetMute": 501, "GetTransportInfo": 501}})
	h.ok("sonos:   volume ?, ?\n", "status")
}

// The public config seal only accepts loopback hosts. Exercise malformed inputs at the
// drivers, which must reject them before trying a connection.
func TestDrivers_AHostThatIsntOne(t *testing.T) {
	h := newSpeakers(t)
	ctx := context.Background()
	for _, kind := range []string{"heos", "musiccast"} {
		for _, host := range []string{"a..b", "..x", "-x"} {
			port := h.heos.Port()
			if kind == "musiccast" {
				port = h.mc.Port()
			}
			cfg := device.SpeakerConfig{Kind: kind, Host: host, Fields: map[string]string{"port": strconv.Itoa(port)}}
			sp, err := device.OpenSpeaker(cfg)
			must(t, err)
			for _, command := range []func() error{
				func() error { _, err := sp.Volume(ctx); return err },
				func() error { return sp.SetVolume(ctx, device.VolumeChange{To: 20}) },
				func() error { return sp.SetVolume(ctx, device.VolumeChange{Step: 5}) },
				func() error { return sp.Mute(ctx, true) },
				func() error { return sp.Mute(ctx, false) },
			} {
				want := fmt.Sprintf("not a host name or IP address: '%s'", host)
				if got := command(); got == nil || got.Error() != want {
					t.Errorf("%s: error = %v, want %q", kind, got, want)
				}
			}
		}
	}
	want(t, "calls", calls(h.heos), []string{})
	want(t, "requests", paths(h.mc), []string{})
}
