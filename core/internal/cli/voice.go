package cli

import (
	"fmt"
	"io"
	"slices"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/py"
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
	// plainVolume says the volume reads as the dlna tool printed it: "N" from vol,
	// "volume: N" in status, with no mute mark (samsungtv). Otherwise it's lgtv's
	// "volume:  N (muted)" in both.
	plainVolume bool
	// argsFirst: the tool checked a command's arguments before it reached the TV
	// (cectv), rather than after connecting (lgtv), so a bad one is said with nothing
	// sent to the TV.
	argsFirst bool
	// levelOnly: vol prints the level alone ("20"), not the volume line (cectv).
	levelOnly bool
	// joinedVolume: the volume line is "volume:  20" or "volume:  20 (muted)" (cectv,
	// androidtv), not lgtv's two printed words, a space after the level even when it
	// isn't muted.
	joinedVolume bool
	// verbs are the tool's own commands, when it answered any other with "unknown command
	// '<verb>'; see: <tool> --help" (cectv); nil when it took whatever beam passed it.
	verbs []string
	// cant are the commands the tool refused by name, each said as cantSays (with %s the
	// command), exit 1: cectv's "app isn't available over HDMI-CEC (...)".
	cant     []string
	cantSays string
	// usageFirst are the commands whose missing (or unfound) argument the tool said before
	// it reached the TV, where the rest are checked after connecting (androidtv: key, app,
	// open). argsFirst is every command's.
	usageFirst []string
	// quietLaunch: app prints nothing once the app opens (androidtv), not "launched <name>".
	quietLaunch bool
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
	"cec": {tool: "cectv", argsFirst: true, levelOnly: true, joinedVolume: true,
		usages: map[string]string{"key": "key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|... (several allowed)"},
		verbs: []string{"", "-h", "--help", "help", "find", "status", "on", "off", "input", "hdmi", "vol", "volume",
			"mute", "unmute", "key", "remote", "pipe", "host", "play", "pause", "stop", "ff", "rew", "next", "prev"},
		cant: []string{"apps", "app", "launch", "open", "youtube", "yt", "ytsearch", "type", "cast", "notify",
			"screen", "shot", "peek", "gridtype"},
		cantSays: "%s isn't available over HDMI-CEC (no apps, casting or typing)",
	},
	"androidtv": {tool: "androidtv", levelOnly: true, joinedVolume: true, quietLaunch: true,
		usageFirst: []string{"key", "app", "open"},
		usages: map[string]string{
			"key":   "key UP|DOWN|ENTER|BACK|HOME|... (several allowed)",
			"input": "input [1-4]",
			"app":   "app <name|package|url>   (see: androidtv apps)",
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
	if v.plainVolume || v.levelOnly {
		return volumeLevelText(vol)
	}
	return v.volumeLine(vol)
}

// first says whether cmd's arguments are checked before connecting (usageFirst).
func (v voice) first(cmd string) bool { return v.argsFirst || slices.Contains(v.usageFirst, cmd) }

// say writes "<tool>: <msg>" to w.
func (v voice) say(w io.Writer, msg any) {
	fmt.Fprintf(w, "%s: %v\n", v.tool, msg)
}

// refuses says what the tool said, by the command's name alone, for a command it didn't
// do: one it couldn't (cant), or one it didn't know (verbs). ok is false for one it took.
func (v voice) refuses(verb string) (msg string, ok bool) {
	if slices.Contains(v.cant, verb) {
		return fmt.Sprintf(v.cantSays, verb), true
	}
	if v.verbs != nil && !slices.Contains(v.verbs, verb) {
		return "unknown command " + py.Repr(verb) + "; see: " + v.tool + " --help", true
	}
	return "", false
}

// volumeLine is the volume as the status says it: "volume:  20 (muted)".
func (v voice) volumeLine(vol device.Volume) string {
	switch {
	case v.plainVolume:
		return "volume: " + volumeLevelText(vol)
	case v.joinedVolume && vol.Muted:
		return "volume:  " + volumeLevelText(vol) + " (muted)"
	case v.joinedVolume:
		return "volume:  " + volumeLevelText(vol)
	}
	return volumeLine(vol)
}

// failed writes that cmd's request failed, as this kind's tool wrote it.
func (v voice) failed(w io.Writer, cmd string, err error) {
	if v.failedAs {
		fmt.Fprintf(w, "%s: %s failed: %v\n", v.tool, cmd, err)
		return
	}
	v.say(w, err)
}
