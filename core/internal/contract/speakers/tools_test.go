//go:build linux || darwin

package speakers

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// beam-core speaker's own command line, which the bash beam runs (the same whichever beam the
// tests are for): what beam never asks, such as a HEOS step past volume_up's 1-10.

// tool runs beam-core speaker with these arguments, and is how it ended.
func (h *home) tool(args ...string) *contract.Result {
	h.t.Helper()
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	p := h.Script(`exec "$HOME/install/bin/beam-core" speaker ` + strings.Join(quoted, " "))
	p.CloseInput()
	return p.Wait()
}

func (h *home) heosTool(args ...string) *contract.Result {
	h.t.Helper()
	return h.tool(append([]string{"heos", loopback, "port=" + strconv.Itoa(h.heos.Port())}, args...)...)
}

func TestTools_HEOSStepsPast10GetThenSet(t *testing.T) {
	h := newSpeakers(t)
	h.heosTool("up", "30").Want(0, "", "")
	h.heosTool("down", "2").Want(0, "", "")
	h.heosTool("down", "90").Want(0, "", "")
	want(t, "calls", without(calls(h.heos)), []string{"heos://player/get_volume?pid=-1234",
		"heos://player/set_volume?pid=-1234&level=60", "heos://player/volume_down?pid=-1234&step=2",
		"heos://player/get_volume?pid=-1234", "heos://player/set_volume?pid=-1234&level=0"})
}

func TestTools_HEOSStatusAndPlayback(t *testing.T) {
	h := newSpeakers(t)
	set(t, h.heos, to{"play": "pause"})
	h.heosTool("status").Want(0, `{"volume": 30, "muted": false, "playback": "PAUSED_PLAYBACK"}`+"\n", "")
	h.heosTool("playback").Want(0, "PAUSED_PLAYBACK\n", "")
	h.heosTool("mute").Want(0, "off\n", "")
}

func TestTools_MusicCastStatus(t *testing.T) {
	h := newSpeakers(t)
	port := "port=" + strconv.Itoa(h.mc.Port())
	h.tool("musiccast", loopback, port, "status").Want(0, `{"volume": 50, "muted": false, "playback": ""}`+"\n", "")
	h.tool("musiccast", loopback, port, "playback").Want(0, "", "")
}

func TestTools_BadInputExits2BeforeAnyConnection(t *testing.T) {
	h := newSpeakers(t)
	for _, c := range []struct {
		args []string
		err  string
	}{{[]string{"up", "0"}, "speaker: up takes a step from 1 to 100\n"},
		{[]string{"mute", "loud"}, "speaker: mute takes on or off\n"},
		{[]string{"status", "x"}, "speaker: status takes nothing more\n"},
		{[]string{"dance"}, "speaker: unknown command 'dance'\n"},
		{[]string{"pid=x", "volume"}, "speaker: not a HEOS player id: 'x'\n"}} {
		h.heosTool(c.args...).Want(2, "", c.err)
	}
	h.tool("zigbee", loopback, "volume").Want(2, "", "speaker: unknown speaker kind 'zigbee' (heos or musiccast)\n")
	want(t, "calls", calls(h.heos), []string{})
}

func TestTools_SonosStatus(t *testing.T) {
	h := newSpeakers(t)
	set(t, h.sonos, to{"muted": true})
	h.tool("sonos", loopback, "status").Want(0, "volume 25\nmute on\nplayback PLAYING\n", "")
	set(t, h.sonos, to{"errors": to{"GetVolume": 501, "GetMute": 501, "GetTransportInfo": 501}})
	h.tool("sonos", loopback, "status").Want(0, "", "")
}

func TestTools_SonosUnknownCommand(t *testing.T) {
	newSpeakers(t).tool("sonos", loopback, "dance").Want(2, "",
		"sonos: unknown command 'dance'; it knows volume, relative_volume, mute, playback, status\n")
}

// beam status on a TV of a kind the Go beam hands back (dlna): the bash beam asks the speaker
// through beam-core speaker, whichever beam the tests are for.

func (h *home) box(speaker string) {
	h.t.Helper()
	h.Config(append([]string{"BEAM_TV=box", `BEAM_TV_box="dlna 127.0.0.9 speaker=` + speaker + `"`}, h.speakerLines()...)...)
}

// statusSpeaker is beam status --json's "speaker".
func (h *home) statusSpeaker() speakerJSON {
	h.t.Helper()
	r := h.Beam("status", "--json")
	r.WantMatch(0, anything, "")
	var s struct{ Speaker speakerJSON }
	if err := json.Unmarshal([]byte(r.Out), &s); err != nil {
		h.t.Fatalf("beam status --json: %v: %q", err, r.Out)
	}
	return s.Speaker
}

func newBashsOwn(t *testing.T) *home {
	h := newHome(t)
	h.handsBack = true
	return h
}

func TestBashsOwn_Status(t *testing.T) {
	h := newBashsOwn(t)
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
		want(t, c.speaker, h.statusSpeaker(), speaker(c.speaker, c.kind, c.volume, false, c.playback))
	}
}

func TestBashsOwn_ASpeakerThatDoesntAnswer(t *testing.T) {
	h := newBashsOwn(t)
	h.box("den")
	set(t, h.heos, to{"mode": "hangup"})
	h.ok("heos:    volume ?\n", "status")
	want(t, "den", h.statusSpeaker(), speaker("den", "heos", -1, false, ""))
	h.box("arc")
	set(t, h.sonos, to{"errors": to{"GetVolume": 501, "GetMute": 501, "GetTransportInfo": 501}})
	h.ok("sonos:   volume ?, ?\n", "status")
}

func TestTools_AHostThatIsntOne(t *testing.T) {
	// A speaker line's, through beam-core speaker: the seal runs no beam whose config names a
	// host that isn't loopback, even one refused before it's looked up
	h := newSpeakers(t)
	for _, host := range []string{"a..b", "-x"} {
		for _, kind := range []string{"heos", "musiccast"} {
			for _, args := range [][]string{{"volume"}, {"volume", "20"}, {"up"}, {"mute", "on"}, {"mute"}} {
				h.tool(append([]string{kind, host}, args...)...).Want(1, "", "speaker: not a host name or IP address: '"+host+"'\n")
			}
		}
	}
	h.tool("musiccast", "a..b", "zone=zone9", "volume").Want(1, "",
		"speaker: not a MusicCast zone: 'zone9' (main, zone2, zone3 or zone4)\n")
	want(t, "calls", calls(h.heos), []string{})
	want(t, "requests", paths(h.mc), []string{})
}
