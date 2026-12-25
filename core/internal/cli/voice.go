package cli

import (
	"fmt"
	"io"
	"slices"

	"github.com/eyadsibai/rimokon/core/internal/commandlist"
	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// A voice is how beam words a kind of TV's messages while that kind's Python tool is
// being ported: each says exactly what its tool said, so the contract suites can hold Go
// to the tool byte for byte. When every driver is in Go, beam gets one way of saying it
// for every TV, and this table goes.
type voice struct {
	// tool is the Python tool whose words beam keeps: every message is "<tool>: ...".
	tool string
	// command is how its hints and usage lines name the command, when that isn't the tool:
	// "beam tv" for an LG, Samsung, Android or HDMI-CEC TV, whose Python tools are gone.
	command string
	// failedAs says how a request the TV refused or didn't answer reads: true is
	// "<tool>: <command> failed: <why>" (lgtv), false the driver's sentence alone,
	// "<tool>: <why>" (samsungtv, whose driver words each failure whole).
	failedAs bool
	// parse is what beam tv <words> does (parseTool), when that isn't what it does for any kind.
	parse func(words []string) (op, []string)
	// usages are the usage lines that differ from the shared ones (usages below), by
	// command.
	usages map[string]string

	// The rest is for a kind whose tool sat behind a function of the bash beam's own
	// (Google Cast's), which said some things itself, as "beam: ...".

	// wrapper is that function's catch-all, %[1]s the TV's name and %[2]s the command's
	// word: said as "beam: <wrapper>", exit 1, without connecting, for each command it
	// didn't pass on to the tool. wraps are the words it did pass on.
	wrapper string
	wraps   map[string]bool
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
	// The rest is for a kind whose function ran the dlna tool (dlna_tv), which said nothing
	// of its own but what the tool said.

	// quietStatus: beam status and beam tv status say nothing on stderr when the TV doesn't
	// answer (dlna_tv sent the tool's words to /dev/null).
	quietStatus bool
	// volumeAlways: a TV that answered has its volume line in status even when it didn't say
	// its volume, with nothing after "volume:  " (many TVs say it only while playing).
	volumeAlways bool
	// toolVol: beam vol is the dlna tool's volume command: nothing, or N alone (any digits,
	// held to 0-100); anything else is the tool's help on stdout, exit 2, once its port
	// setting is checked (dlna.Port), as the tool checked it first.
	toolVol bool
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
	// '<verb>'; see: beam tv --help" (cectv); nil when it took whatever beam passed it.
	verbs []string
	// cant are the commands the tool refused by name, and what beam says the TV can't do
	// for each ("beam: the desk (cec) can't open apps", exit 2), whatever their arguments.
	cant map[string]string
	// help is beam tv --help (and beam tv alone) for the kind. "" is an LG TV's (tvHelpText).
	help string
	// usageFirst are the commands whose missing (or unfound) argument the tool said before
	// it reached the TV, where the rest are checked after connecting (androidtv: key, app,
	// open). argsFirst is every command's.
	usageFirst []string

	// discovers: beam tv find is beam discover.
	discovers bool
	// casts: beam tv cast is all of beam cast, its queue's commands too; another kind's plays what
	// it's given. castsToHost: it says first when the TV has no address.
	casts, castsToHost bool
	// statusWhy: beam tv status says why the TV didn't answer, once it has said the rest.
	statusWhy bool
}

// usages are what each command takes, as its usage line says after "usage: <tool> ".
var usages = map[string]string{
	"vol":        "vol [N|up|down]",
	"app":        "app <name|id> [--params JSON]",
	"close":      "close [--home] <name|id>",
	"key":        "key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|EXIT|MENU|INFO|VOLUMEUP|... (several allowed)",
	"key --hold": "key --hold <duration> <key> (for example: --hold 1s RIGHT; up to 30s)",
	"notify":     "notify [--wake] <message> | --stdin",
	"open":       "open <url> | --stdin",
	"type":       "type [--enter] <text> | --stdin   (with the TV's keyboard open)",
	"gridtype":   "gridtype [--replace] <text>   (Plex, Prime Video or Shahid, search open)",
	"peek":       "peek [seconds between frames]",
	"youtube":    "youtube <url|id> | --stdin",
}

// voices are the voices by kind. A kind with none (one whose driver isn't ported from a
// Python tool) speaks as beam, with the shared usages and "<command> failed: ...".
var voices = map[string]voice{
	"roku": {command: "rimokon tv", failedAs: true, help: commandlist.Text(rokuHelp), parse: parseRoku},

	"lg": {tool: "lgtv", command: "rimokon tv", failedAs: true, parse: parseTV},
	"samsung": {tool: "samsungtv", command: "rimokon tv", parse: parseSamsung, discovers: true, plainVolume: true, help: commandlist.Text(samsungHelp), usages: map[string]string{
		"key":   "key UP|DOWN|ENTER|RETURN|HOME|... (several allowed)",
		"input": "input [N]   (N = HDMI number)",
	}},
	"chromecast": {tool: "chromecast", parse: parseChromecast, casts: true, help: commandlist.Text(chromecastHelp),
		wrapper: "%[1]s is a Google Cast device (kind chromecast): rimokon cast, vol, mute, and rimokon tv play, pause, " +
			"stop, youtube work; '%[2]s' doesn't",
		wraps: map[string]bool{"status": true, "host": true, "on": true, "vol": true, "volume": true, "mute": true, "unmute": true,
			"play": true, "pause": true, "stop": true, "youtube": true},
		notOn:        "the Chromecast at %s doesn't answer; is its TV on?",
		youtubeUsage: "usage: rimokon tv youtube <url|id>",
		joinedVolume: true,
		badVolume:    "the volume is a number from 0 to 100, up or down",
		noAppList:    true,
	},
	"dlna": {tool: "dlna", parse: parseDLNA, casts: true, castsToHost: true, help: commandlist.Text(dlnaHelp),
		wrapper: "%[1]s is set up for casting only (kind dlna): rimokon cast, vol, mute work; '%[2]s' doesn't",
		wraps: map[string]bool{"status": true, "host": true, "vol": true, "volume": true, "mute": true, "unmute": true,
			"cast": true},
		noAppList:    true,
		levelOnly:    true,
		joinedVolume: true,
		quietStatus:  true,
		statusWhy:    true,
		volumeAlways: true,
		toolVol:      true,
	},
	"cec": {tool: "cectv", command: "rimokon tv", argsFirst: true, levelOnly: true, joinedVolume: true,
		usages: map[string]string{"key": "key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|... (several allowed)"},
		verbs: []string{"", "-h", "--help", "help", "find", "status", "on", "off", "input", "hdmi", "vol", "volume",
			"mute", "unmute", "key", "remote", "pipe", "host", "play", "pause", "stop", "ff", "rew", "next", "prev"},
		// What it couldn't do, said as beam says what a TV can't: exit 2 (design #102, Q3)
		cant: map[string]string{"apps": "list its apps", "app": "open apps", "launch": "open apps",
			"open": "open a link", "youtube": "play a YouTube video", "yt": "play a YouTube video",
			"ytsearch": "show a YouTube search on its screen", "type": "type", "cast": "cast",
			"notify": "show a message", "screen": "turn its screen off or on", "shot": "take a screenshot",
			"peek": "take a screenshot", "gridtype": "type on an app's letter grid", "pair": "pair",
			"close": "close apps"},
		help: commandlist.Text(cecHelp),
	},
	"androidtv": {tool: "androidtv", command: "rimokon tv", parse: parseAndroidTV, levelOnly: true, joinedVolume: true,
		usageFirst: []string{"key", "app", "open"},
		usages: map[string]string{
			"key":      "key UP|DOWN|ENTER|BACK|HOME|... (several allowed)",
			"input":    "input [1-4]",
			"app":      "app <name|package|url>   (see: rimokon tv apps)",
			"close":    "close <name|package>",
			"type":     "type [--enter] [--adb] <text> | --stdin",
			"ytsearch": "ytsearch <query> | --stdin",
			"cast":     "cast <file|dir|url>...   (see: cast --help)",
			"seek":     "seek <secs|M:SS|H:MM:SS|+N|-N>",
			"apps":     "apps [--json]",
		},
		verbs: []string{"", "-h", "--help", "help", "pair", "status", "on", "off", "vol", "volume", "mute", "unmute",
			"play", "pause", "stop", "ff", "rew", "next", "prev", "input", "hdmi", "apps", "app", "launch", "foreground",
			"open", "youtube", "yt", "ytsearch", "key", "type", "remote", "pipe", "cast", "host", "adb", "shot", "peek",
			"playing", "seek", "close", "moonlight"},
		// What it couldn't do, said as beam says what a TV can't: exit 2 (design #100, Q11)
		cant: map[string]string{"notify": "show a message", "screen": "turn its screen off or on",
			"gridtype": "type on an app's letter grid"},
		help: commandlist.Text(androidtvHelp),
	},
}

// androidtvHelp is androidtv --help, with beam tv's name for each command.
const androidtvHelp = `rimokon tv — the TV's own commands, whatever speaker is linked (rimokon tv vol is the
TV's volume, rimokon vol the speaker's). On an Android TV or Google TV:

Works with Google TV and Android TV sets and boxes (Sony, Philips, TCL, Hisense, Sharp,
Chromecast with Google TV, Nvidia Shield, ...) over the protocol Google's own phone remote
uses: no developer mode, no ADB. Pair once; the TV shows a code to type here.

= pair: pair; type the code the TV shows
  rimokon tv pair [ip]         pair; type the code the TV shows. With an address: the TV
                               there, which becomes the current one once it's paired
= status: power state, app on screen, volume
  rimokon tv status            power state, foreground app, volume (with ADB: what's playing)
= on: turn the TV on
= off: standby
  rimokon tv on | off          power on / standby
= vol: show or set the volume
  rimokon tv vol [N|up|down]   show or set volume
= mute: mute | zsh:
= unmute: unmute | zsh:
  rimokon tv mute | unmute
= play: play
= pause: pause
= stop: stop
= ff: fast forward
= rew: rewind
= next: next
= prev: previous
  rimokon tv play|pause|stop|ff|rew|next|prev
= input: input menu, or HDMI N
  rimokon tv input [N]         open the input menu, or switch to HDMI N
= apps: apps known by name
  rimokon tv apps [--json]     the apps installed (with ADB), or the ones ` + "`" + `app` + "`" + ` knows by name
= app: launch an app or open a link
  rimokon tv app <name|package|url>
                               launch an app (e.g. rimokon tv app netflix), or open a link in
                               the app that handles it; with ADB, any app on the home screen by name
= foreground: the app on screen
  rimokon tv foreground        the app on screen (its package)
= open: open a link on the TV
  rimokon tv open <url>        open a link on the TV
= youtube: play a YouTube video
  rimokon tv youtube <url|id>  play a video in the YouTube app
= ytsearch: search YouTube
  rimokon tv ytsearch <query>  search YouTube; one JSON line per video (id, title, channel, ...)
                               open, youtube and ytsearch take --stdin instead: the link or
                               search on stdin's first line, kept out of the process list
= key: press remote keys
  rimokon tv key <KEY>...      press remote keys (UP DOWN LEFT RIGHT ENTER BACK HOME MENU ...
                               or any Android key name, e.g. SETTINGS, CHANNEL_UP)
= type: type into the text field on screen
  rimokon tv type [--enter] [--adb] <text>
                               type into the text field on screen (a search box, say); with
                               ADB, a field the remote's keyboard can't reach gets key presses
= remote: interactive remote in this terminal
  rimokon tv remote            interactive remote in this terminal
= pipe: drive one connection from stdin
  rimokon tv pipe              one connection driven from stdin, for the bar widget:
                               key NAME · text STR · enter · del [N] · wake · move DX DY ·
                               click · scroll N (the touchpad, as arrows and OK) · seek SECS
                               (ADB); prints {"ready", "pad": "dpad"}, {"power"}, {"app"} and,
                               with ADB, {"playing"} each second something plays
= cast: play videos on the TV
  rimokon tv cast <file|url>...  play videos on the TV (rimokon cast: Google Cast when the TV's
                               cast field enables it, which rimokon setup adds; else DLNA)
= host: the TV's address
  rimokon tv host              print the TV's address

With network debugging (ADB) on the TV, set up once with ` + "`" + `rimokon tv adb setup` + "`" + `:
= adb: network debugging (ADB): set up, check, stop
  rimokon tv adb [status|setup|pair|connect|off]
                               set up, check or stop using network debugging (see below)
= shot: save a screenshot of the TV (ADB)
  rimokon tv shot [file|-]     save a screenshot of the TV (PNG; default ~/Pictures/tv-<time>.png,
                               - writes it to stdout). Protected video (Netflix, live TV) is black
= peek: watch the TV's screen in a window (ADB)
  rimokon tv peek [secs]       watch the TV's screen in a window (mpv), a new frame every
                               secs (default 1)
= playing: what's playing and where (ADB)
  rimokon tv playing [--json]  what's playing in any app that says so: title, state, position
= seek: jump in what's playing (ADB) | zsh: jump in what is playing (ADB)
  rimokon tv seek <secs|H:MM:SS>  jump there in what's playing, in the app's fast-forward and
                               rewind steps (Android has no seek command)
= close: stop an app (ADB)
  rimokon tv close <app>       stop an app (force-stop)
= moonlight: open Moonlight (rimokon screen uses it)
  rimokon tv moonlight [<host-uuid> <app-id>]
                               open Moonlight (rimokon screen uses it): with ADB and a host,
                               straight into that host's app

Network debugging is Android's developer interface over Wi-Fi. Turn on Developer options
(Settings > System > About: press OK on "Build" 7 times), then in Developer options
"USB debugging" and "Network debugging" (Android 9/10, Shield) or "Wireless debugging"
(Android 11+). ` + "`" + `rimokon tv adb setup` + "`" + ` walks through it: Android 11+ pairs with a code
(adb pair), older TVs connect on port 5555 and show "Allow USB debugging?", which you accept.
It needs adb (platform-tools). Rimokon keeps adb = true in the TV's table; adb keeps its key in ~/.android.

Not available on Android TV: notify (Android TV shows no pop-up for a notification posted
from outside an app), screen on/off, gridtype. Works on the current TV in ~/.config/rimokon/config.toml
(RIMOKON_TV=<name> picks another); the pairing certificate is in ~/.config/rimokon/keys/.
ANDROIDTV_HOST overrides the address (ADB stays with the configured TV). The remote's ports
are 6466 and 6467; the TV's api_port and pair_port fields change them (for an emulator, say).`

// cecHelp is beam tv --help for an HDMI-CEC TV.
const cecHelp = `rimokon tv — the TV this computer is plugged into, over HDMI-CEC. No network needed.

= status: power state and volume
  rimokon tv status            the TV's power, and the volume when an audio system reports it
= on: turn the TV on
= off: standby
  rimokon tv on | off          turn the TV on / put it in standby
= input: switch the TV to this computer
  rimokon tv input             switch the TV to this computer (make it the active source)
= vol: show or set the volume
  rimokon tv vol [N|up|down]   show or set the volume (through the audio system, else the TV)
= mute: mute | zsh:
= unmute: unmute | zsh:
  rimokon tv mute | unmute
= play: play
= pause: pause
= stop: stop
= ff: fast forward
= rew: rewind
= next: next
= prev: previous
  rimokon tv play|pause|stop|ff|rew|next|prev
= key: press remote keys
  rimokon tv key <KEY>...      press remote keys (UP DOWN LEFT RIGHT ENTER BACK HOME MENU INFO ...)
= remote: interactive remote in this terminal
  rimokon tv remote            interactive remote in this terminal
= pipe: drive one connection from stdin
  rimokon tv pipe              one connection driven from stdin, for the bar widget:
                               key NAME · enter · wake
= find: list the CEC adapters on this computer
  rimokon tv find [--json]     list the CEC adapters on this computer (rimokon adapters)
= host: the TV's adapter
  rimokon tv host              print the TV's adapter ("auto": the first one found)

Linux only: it drives libcec's cec-client. HDMI-CEC has no apps, casting or typing, so
apps, app, open, youtube, ytsearch, type, cast, notify, screen, shot, peek and gridtype aren't
available. A TV takes the keys it chooses to: power, volume and input work on most, the
arrows and OK on many. CECTV_ADAPTER overrides the TV's adapter (a port from ` + "`" + `rimokon adapters` + "`" + `,
or auto).`

// voiceOf is kind's voice. No kind is an LG TV: with none set up, beam looks for an LG
// one, as the bash beam does.
func voiceOf(kind string) voice {
	if kind == "" {
		kind = config.DefaultKind
	}
	if v, ok := voices[kind]; ok {
		if v.tool == "" {
			v.tool = naming.Command()
		}
		return v
	}
	return voice{tool: naming.Command(), command: naming.New, failedAs: true}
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

// refuses says what the TV can't do (what, for cantDo), or what its tool said (msg, exit 1),
// for a command the tool didn't do, by the command's name alone: one it couldn't (cant),
// or one it didn't know (verbs). ok is false for one it took.
func (v voice) refuses(verb string) (what, msg string, ok bool) {
	if what, ok := v.cant[verb]; ok {
		return what, "", true
	}
	if v.verbs != nil && !slices.Contains(v.verbs, verb) {
		return "", "unknown command " + py.Repr(verb) + "; see: " + v.named() + " --help", true
	}
	return "", "", false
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
