package cli

import (
	"fmt"
	"io"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// A voice is how beam words a kind of TV's messages while that kind's Python tool is
// being ported: each says exactly what its tool said, so the contract suites can hold Go
// to the tool byte for byte. When every driver is in Go, beam gets one way of saying it
// for every TV, and this table goes.
type voice struct {
	// tool is the Python tool whose words beam keeps: every message is "<tool>: ...".
	tool string
	// failedAs says how a request the TV refused or didn't answer reads: true is
	// "<tool>: <command> failed: <why>" (lgtv), false the driver's sentence alone,
	// "<tool>: <why>" (samsungtv, whose driver words each failure whole).
	failedAs bool
	// usages are the usage lines that differ from the shared ones (usages below), by
	// command.
	usages map[string]string

	// The rest is for a kind whose tool sat behind a function of the bash beam's own
	// (chromecast_tv), which said some things itself, as "beam: ...".

	// wrapper is that function's catch-all, %[1]s the TV's name and %[2]s the command's
	// word: said as "beam: <wrapper>", exit 1, without connecting, for each command it
	// didn't pass on to the tool. wraps are the words it did pass on.
	wrapper string
	wraps   map[string]bool
	// tvWords says beam tv <command> was beam <command> (the same function ran both),
	// for the commands in wraps.
	tvWords bool
	// notOn is what beam on said after the tool's own line when the TV didn't answer
	// ("beam: <notOn>", exit 1), %s the TV's address. Without it, a driver with no Waker
	// can't do beam on yet (the bash beam does it).
	notOn string
	// youtubeUsage is what the function said, as "beam: <youtubeUsage>", exit 1, unless
	// beam youtube had one argument; the tool then read --stdin and the link itself, and
	// said what was wrong with them in its own voice, exit 2.
	youtubeUsage string
	// badVolume, when set, is the tool's way with volume (chromecast.py's): beam vol
	// prints the level alone, after a change too; the status line is
	// "volume:  N[ (muted)]"; and anything but a number, up or down is
	// "<tool>: <badVolume>", exit 2.
	badVolume string
	// noAppList is a kind the bash beam's apps --all knew can't list its apps: it said so
	// without connecting.
	noAppList bool
	// plainVolume says the volume reads as the dlna tool printed it: "N" from vol,
	// "volume: N" in status, with no mute mark (samsungtv). Otherwise it's lgtv's
	// "volume:  N (muted)" in both.
	plainVolume bool
}

// usages are what each command takes, as its usage line says after "usage: <tool> ".
var usages = map[string]string{
	"vol":      "vol [N|up|down]",
	"app":      "app <name|id> [--params JSON]",
	"close":    "close [--home] <name|id>",
	"key":      "key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|EXIT|MENU|INFO|VOLUMEUP|... (several allowed)",
	"notify":   "notify <message>",
	"open":     "open <url> | --stdin",
	"type":     "type [--enter] <text> | --stdin   (with the TV's keyboard open)",
	"gridtype": "gridtype [--replace] <text>   (Plex, Prime Video or Shahid, search open)",
	"peek":     "peek [seconds between frames]",
	"youtube":  "youtube <url|id> | --stdin",
}

// voices are the voices by kind. A kind with none (one whose driver isn't ported from a
// Python tool) speaks as beam, with the shared usages and "<command> failed: ...".
var voices = map[string]voice{
	"lg": {tool: "lgtv", failedAs: true},
	"samsung": {tool: "samsungtv", plainVolume: true, usages: map[string]string{
		"key":   "key UP|DOWN|ENTER|RETURN|HOME|... (several allowed)",
		"input": "input [N]   (N = HDMI number)",
	}},
	"chromecast": {tool: "chromecast",
		wrapper: "%[1]s is a Google Cast device (kind chromecast): beam cast, vol, mute, and beam tv play, pause, " +
			"stop, youtube work; '%[2]s' doesn't",
		wraps: map[string]bool{"status": true, "on": true, "vol": true, "volume": true, "mute": true, "unmute": true,
			"play": true, "pause": true, "stop": true, "youtube": true},
		tvWords:      true,
		notOn:        "the Chromecast at %s doesn't answer; is its TV on?",
		youtubeUsage: "usage: beam tv youtube <url|id>",
		badVolume:    "the volume is a number from 0 to 100, up or down",
		noAppList:    true,
	},
}

// voiceOf is kind's voice. No kind is an LG TV: with none set up, beam looks for an LG
// one, as the bash beam does.
func voiceOf(kind string) voice {
	if kind == "" {
		kind = "lg"
	}
	if v, ok := voices[kind]; ok {
		return v
	}
	return voice{tool: "beam", failedAs: true}
}

// usage is cmd's usage line: "usage: <tool> <what it takes>".
func (v voice) usage(cmd string) string {
	u, ok := v.usages[cmd]
	if !ok {
		u, ok = usages[cmd]
	}
	if !ok {
		u = cmd
	}
	return "usage: " + v.tool + " " + u
}

// volume is the volume as vol prints it.
func (v voice) volume(vol device.Volume) string {
	if v.plainVolume {
		return volumeLevelText(vol)
	}
	return volumeLine(vol)
}

// volumeLine is status's volume line: samsungtv's plain one, chromecast.py's (no trailing
// space after the level), or lgtv's.
func (v voice) volumeLine(vol device.Volume) string {
	switch {
	case v.plainVolume:
		return "volume: " + volumeLevelText(vol)
	case v.badVolume != "":
		mark := ""
		if vol.Muted {
			mark = " (muted)"
		}
		return fmt.Sprintf("volume:  %d%s", vol.Level, mark)
	}
	return volumeLine(vol)
}

// say writes "<tool>: <msg>" to w.
func (v voice) say(w io.Writer, msg any) {
	fmt.Fprintf(w, "%s: %v\n", v.tool, msg)
}

// failed writes that cmd's request failed, as this kind's tool wrote it.
func (v voice) failed(w io.Writer, cmd string, err error) {
	if v.failedAs {
		fmt.Fprintf(w, "%s: %s failed: %v\n", v.tool, cmd, err)
		return
	}
	v.say(w, err)
}
