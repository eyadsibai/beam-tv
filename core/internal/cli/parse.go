package cli

import (
	"strings"
)

// op is a command Go does.
type op int

const (
	opNone op = iota
	opStatus
	opStatusJSON
	opOn
	opOff
	opVol
	opMute
	opUnmute
	opPipe
	opRemote
	opApp
	opClose
	opInput
	opKey
	opNotify
	opAppsAll
	opOpen
	opType
	opGridType
	opShot
	opPeek
	opTestScreen
	opMedia
	opPair
	opDevmode
	opYoutube
	opYoutubeSearch
	opSonos
	// beam tv <command>: the TV's own, whatever speaker is linked (tv.go)
	opTVStatus
	opTVDevmode
	opTVApps
	opTVYtsearch
	opTVForeground
	opTVScreen
	opTVHost
	opTVCast
	opTVHelp
	opTVUnknown
	opToolStatus  // beam tv status: the TV's tool's own status (cectv: exit 1 when the TV isn't on)
	opToolHelp    // beam tv, beam tv --help: the TV's tool's own help
	opToolCommand // beam tv find|host|adb|...: the TV's tool's own commands (device.ToolCommander)
	opTVPlaying   // beam tv playing and seek: what plays in the TV's own apps (device.Seeker)
	opTVSeek
)

// toWrapper says whether the bash beam passed o to the TV's function ($TV): what it
// didn't (apps --all, status --json, ...) the function never saw.
func toWrapper(o op) bool {
	switch o {
	case opStatusJSON, opAppsAll, opDevmode, opYoutubeSearch:
		return false
	}
	return true
}

// reachesTool says whether the bash beam runs o as the TV's tool's own command of the
// same name (beam app x is cectv app x), so a tool that refused that command by name
// (voice.refuses) is to be heard. Not beam's own: status --json, apps --all, devmode,
// youtube search.
func reachesTool(o op) bool {
	switch o {
	case opStatusJSON, opAppsAll, opDevmode, opYoutubeSearch, opNone:
		return false
	}
	return true
}

// parseTool is the command Go does for beam tv <words> on a TV kind (the TV's
// tool's command, run as that tool ran it, or the bash beam's function's for the kind),
// or opNone: an LG TV's is parseTV's, lgtv's, a Samsung's parseSamsung's, samsungtv's, and an
// Android TV's parseAndroidTV's, androidtv's.
func parseTool(kind string, words []string) (op, []string) {
	if kind == "lg" {
		return parseTV(words)
	}
	if len(words) == 0 {
		switch kind {
		case "samsung":
			return opTVHelp, nil
		case "chromecast", "dlna":
			return opTVUnknown, []string{""} // no help of its own: voice.wrapper says what works
		}
		return opToolHelp, nil
	}
	if kind == "samsung" {
		return parseSamsung(words)
	}
	if kind == "androidtv" {
		return parseAndroidTV(words)
	}
	if kind == "chromecast" {
		return parseChromecast(words)
	}
	if kind == "dlna" {
		return parseDLNA(words)
	}
	switch words[0] {
	case "-h", "--help", "help":
		return opToolHelp, nil
	case "find", "host":
		return opToolCommand, words
	case "status":
		return opToolStatus, words[1:]
	case "hdmi":
		return opInput, words[1:]
	case "next", "prev":
		return opMedia, words
	case "apps", "devmode", "youtube":
		return opNone, nil // the tool's own, not beam's
	}
	return parse(words)
}

// sleepTimer says whether off's arguments set or cancel a sleep timer (sleep.go).
func sleepTimer(args []string) bool {
	return len(args) > 0 && (args[0] == "--in" || args[0] == "--cancel" || strings.HasPrefix(args[0], "--in="))
}

// parse is the command Go does for these words (after the options), or opNone.
func parse(words []string) (op, []string) {
	if len(words) == 0 {
		return opNone, nil
	}
	cmd, args := words[0], words[1:]
	if cmd == "tv" { // beam tv on and off; any other beam tv <command> is the TV's tool's (parseTool)
		if !tvOnOff(words) {
			return opNone, nil
		}
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "status":
		if len(args) > 0 && args[0] == "--json" {
			return opStatusJSON, args
		}
		return opStatus, args
	case "on":
		return opOn, args
	case "off":
		if sleepTimer(args) {
			return opNone, nil
		}
		return opOff, args
	case "vol", "volume":
		return opVol, args
	case "mute":
		return opMute, args
	case "unmute":
		return opUnmute, args
	case "pipe":
		return opPipe, args
	case "remote":
		return opRemote, args
	case "app":
		return opApp, args
	case "close":
		return opClose, args
	case "input":
		return opInput, args
	case "key":
		return opKey, args
	case "notify":
		return opNotify, args
	case "open":
		return opOpen, args
	case "type":
		return opType, args
	case "gridtype":
		return opGridType, args
	case "shot":
		return opShot, args
	case "peek":
		return opPeek, args
	case "test-screen":
		return opTestScreen, args
	case "play", "pause", "stop", "ff", "rew":
		return opMedia, words // the action first
	case "pair":
		return opPair, args
	case "devmode":
		return opDevmode, args
	case "youtube":
		if len(args) > 0 && args[0] == "search" {
			return opYoutubeSearch, args[1:]
		}
		if len(args) == 0 && isScene("youtube") { // a scene from before this was a command: it runs (run)
			return opNone, nil
		}
		return opYoutube, args
	case "sonos":
		return opSonos, args
	case "apps": // only --all: plain beam apps is the favourites (favourites.go), an own command
		if allApps(args) {
			return opAppsAll, args
		}
	}
	return opNone, nil
}
