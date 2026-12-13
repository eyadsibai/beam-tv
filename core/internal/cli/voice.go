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
	// command is how its hints and usage lines name the command, when that isn't the tool:
	// "beam tv" for an LG TV, whose Python lgtv is gone.
	command string
	// failedAs says how a request the TV refused or didn't answer reads: true is
	// "<tool>: <command> failed: <why>" (lgtv), false the driver's sentence alone,
	// "<tool>: <why>" (samsungtv, whose driver words each failure whole).
	failedAs bool
	// usages are the usage lines that differ from the shared ones (usages below), by
	// command.
	usages map[string]string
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
	"lg": {tool: "lgtv", command: "beam tv", failedAs: true},
	"samsung": {tool: "samsungtv", plainVolume: true, usages: map[string]string{
		"key":   "key UP|DOWN|ENTER|RETURN|HOME|... (several allowed)",
		"input": "input [N]   (N = HDMI number)",
	}},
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

// named is what the voice's hints call the command: "see: <named> apps".
func (v voice) named() string {
	if v.command != "" {
		return v.command
	}
	return v.tool
}

// usage is cmd's usage line: "usage: <named> <what it takes>".
func (v voice) usage(cmd string) string {
	u, ok := v.usages[cmd]
	if !ok {
		u, ok = usages[cmd]
	}
	if !ok {
		u = cmd
	}
	return "usage: " + v.named() + " " + u
}

// volume is the volume as vol prints it.
func (v voice) volume(vol device.Volume) string {
	if v.plainVolume {
		return volumeLevelText(vol)
	}
	return volumeLine(vol)
}

// volumeLine is status's volume line.
func (v voice) volumeLine(vol device.Volume) string {
	if v.plainVolume {
		return "volume: " + volumeLevelText(vol)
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
