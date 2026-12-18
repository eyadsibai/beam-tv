// Package cli is the Go beam: the command line, which device a command goes to, and
// what beam prints. It's built up a step at a time beside the bash beam (.local/bin/beam),
// which runs it for the commands it has and takes back the rest:
//
//	beam status [--json], beam on, beam off, beam vol [N|up|down], beam mute, beam unmute
//	(and beam tv on, beam tv off), beam pipe, beam remote, beam app, close, input, key,
//	notify, apps --all [--json], open, type, gridtype, shot, peek, play, pause, stop, ff,
//	rew, pair, devmode, youtube <url|id> and youtube search --on-tv on an LG TV; the same
//	on a Samsung TV but devmode and youtube search --on-tv; on an Android TV but devmode and
//	youtube search --on-tv, and its beam tv [<command>] too; beam
//	status [--json], on, vol, mute, unmute, play, pause, stop and youtube <url|id> (beam tv
//	<them> too) on a Google Cast device, with what it can't do said as the bash beam said it;
//	and beam vol, mute and unmute through a speaker (Sonos, HEOS, MusicCast), for any TV or
//	none, its line in status, and beam sonos (speaker.go, soco.go);
//	beam adapters [--json], with no TV at all (adapters.go); and beam tvs, speakers, use, link
//	and forget (settings.go), log and logs (logs.go), and library (library.go); and
//	beam screen and beam headless, the TV as a wireless second screen, for any TV or none
//	(wireless.go); the sleep timer, beam tv off --in and --cancel (sleep.go); beam mcp, for AI
//	apps (mcp.go); beam cast, beam seek and beam gui; beam mpris, the media keys (mpris.go);
//	beam help and beam menu, the Omarchy menu's rows (menu.go); and beam apps, your favourites
//	and which the TV can open (favourites.go), beam videos (videos.go) and beam youtube search,
//	listed here, for any TV or none (youtube.go)
//
// What no TV can be reached for, Go says itself, for any command: a TV that isn't there, a
// kind there isn't, and devmode on a TV that isn't LG's (core/internal/contract/refusals).
// Anything else (a kind Go hasn't yet, a command that isn't here yet, settings it
// can't read) goes back to the bash beam unchanged: Go hands over with BEAM_CORE_DECLINED=1 set,
// and the bash beam never hands it to Go again. What Go does, it prints exactly as the
// bash beam prints it, held to that by the contract tests (core/internal/contract/lg,
// core/internal/contract/speakers, ...), which run both.
package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/androidtv"  // registers the androidtv driver
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/cec"        // registers the cec driver
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/chromecast" // registers the chromecast driver
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/dlnatv"     // registers the dlna driver
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/lg"         // registers the lg driver
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/samsung"    // registers the samsung driver
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/sleeptimer"
)

// bashCommands are the commands the bash beam knows (its main, and those it runs before
// it), so a word that's one of them is never taken for a TV's name.
var bashCommands = []string{"", "-h", "--help", "help", "setup", "discover", "tvs", "speakers", "scenes",
	"use", "link", "forget", "status", "tv", "on", "off", "apps", "sonos", "vol", "volume", "mute", "unmute",
	"pipe", "remote", "app", "close", "input", "key", "notify", "open", "type", "gridtype", "shot", "peek",
	"play", "pause", "stop", "ff", "rew", "pair", "cast", "seek", "videos", "library", "gui", "screen", "headless", "devmode", "wait-tv", "firewall",
	"mpris", "menu", "web", "doctor", "mcp", "youtube", "logs", "log", "adapters"}

func isBashCommand(word string) bool {
	for _, c := range bashCommands {
		if c == word {
			return true
		}
	}
	return false
}

// handOver runs the bash beam with argv as it came, and doesn't return when it can.
// Tests replace it.
var handOver = func(script string, argv, env []string) error {
	return syscall.Exec(script, append([]string{script}, argv...), env)
}

// beam is one run of the Go beam.
type beam struct {
	argv           []string // as given, for handing over
	env            []string // the environment as it came, for handing over
	script         string   // the bash beam (BEAM_SCRIPT), "" when not run by it
	startedAs      string   // what it was started as (BEAM_STARTED_AS): a link to it, most often
	serves         bool     // it runs until it's stopped: a signal is how it ends, and no error
	stdout, stderr io.Writer
	wantTV, wantSp string
	// A scene's line for the scene's TV (BEAM_SCENE_TV, from sceneLine): sceneTV is the TV the
	// scene was told, none for the current one, which its commands go by once BEAM_TV's found
	inScene   bool
	sceneTV   string
	scenes    []string // the scenes this runs in, outermost first: BEAM_SCENES
	settings  *config.Dict
	pythonExe string // BEAM_PYTHON as it came, before the config is exported (as the bash beam's PYTHON)
	start     time.Time
	words     []string       // the command, past the options and a TV's name: for the log's line
	logErr    string         // the error for the log's line, when stderr's names what mustn't be logged
	endBy     syscall.Signal // the signal Main ends this process by, when one stopped the command
	half      bool           // beam-core tv: the bash beam's TV half, which never hands back (TV)
	logAs     string         // the component of the log's line ("": beam-core; "-": no line)
	undo      *undoable      // beam setup's, while a TV is half set up
}

// Main runs beam with its arguments (without the program name) and returns the exit code.
func Main(args []string) int {
	start := time.Now()
	args = sleepFiring(args)
	errs := &beamlog.LastLine{W: os.Stderr}
	b := &beam{argv: args, env: os.Environ(), script: os.Getenv("BEAM_SCRIPT"), stdout: os.Stdout, stderr: errs,
		pythonExe: os.Getenv("BEAM_PYTHON"), start: start}
	if as := os.Getenv("BEAM_STARTED_AS"); as != "" {
		b.startedAs, _ = filepath.Abs(as)
	}
	os.Unsetenv("BEAM_SCRIPT")
	os.Unsetenv("BEAM_STARTED_AS")
	// A scene's line has both (sceneLine); BEAM_SCENE_TV alone is someone's own, and nothing
	b.sceneTV, b.inScene = os.LookupEnv("BEAM_SCENE_TV")
	_, tvToo := os.LookupEnv("BEAM_TV")
	b.inScene = b.inScene && tvToo
	os.Unsetenv("BEAM_SCENE_TV")                  // (still in b.env: the bash beam, handed the line, goes by it too)
	if s, ok := os.LookupEnv("BEAM_SCENES"); ok { // the scenes this one runs in (sceneLine)
		b.scenes = strings.Split(s, "\n")
		os.Unsetenv("BEAM_SCENES")
	}
	if os.Getenv("BEAM_CORE_DECLINED") != "" {
		// handed back already, and back here: the beam beside this program is this program
		fmt.Fprintln(b.stderr, "beam: the bash beam ran the Go beam again; reinstall Beam")
		return 127
	}
	code := b.run(context.Background(), args)
	// The log's line, as the bash beam writes it (a command handed to it, it logs itself)
	name, quiet := beamlog.Name(b.words, isScene)
	lastErr := b.logErr
	if lastErr == "" {
		lastErr = strings.TrimPrefix(errs.Last(), "beam: ") // redacted by beamlog
	}
	if b.serves && b.endBy != 0 {
		beamlog.Stopped(b.logAs, name, code, time.Since(start))
	} else if b.logAs != "-" {
		beamlog.CommandBy(cmp.Or(b.logAs, "beam-core"), name, code, time.Since(start), lastErr, quiet)
	}
	if b.endBy != 0 {
		endBySignal(b.endBy)
	}
	return code
}

// sleepFiring is the command as a sleep timer of Beam 0.8.0 or older gives it, while its
// process still waits (macOS): with BEAM_SLEEP_FIRING set, beam -t <tv> tv off is to turn off
// the TV of exactly that name, or none, which beam --sleep-timer off <tv> does. The variable
// goes, so that nothing beam runs takes it on.
func sleepFiring(args []string) []string {
	if os.Getenv("BEAM_SLEEP_FIRING") != "" && len(args) == 4 && args[0]+" "+args[2]+" "+args[3] == "-t tv off" {
		args = []string{sleeptimer.Hidden, "off", args[1]}
	}
	os.Unsetenv("BEAM_SLEEP_FIRING")
	return args
}

// bashBeam is the bash beam: the one that ran this, or, run by hand, where the one beside this
// program would be ("" when that can't be told).
func (b *beam) bashBeam() string {
	if b.script != "" {
		return b.script
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), "beam")
}

// beamNow is the bash beam for a server to run, which may go on for days. An update of Beam can
// take the folder of the one that started it away (Homebrew has one for each version): then it's
// what's at the path that beam was started by, the new one's.
func (b *beam) beamNow() string {
	self := b.bashBeam()
	if _, err := os.Stat(self); err != nil && b.startedAs != "" {
		if _, err := os.Stat(b.startedAs); err == nil {
			return b.startedAs
		}
	}
	return self
}

// declined hands the command to the bash beam: it isn't one Go has yet, or not for this TV.
func (b *beam) declined() int {
	return b.handBack("1")
}

func (b *beam) handBack(reason string) int {
	if b.half {
		fmt.Fprintf(b.stderr, "beam: beam-core tv can't do %s\n", strings.Join(b.argv, " "))
		return 2
	}
	script := b.bashBeam()
	if st, err := os.Stat(script); script == "" || err != nil || st.IsDir() {
		fmt.Fprintf(b.stderr, "beam: %s isn't in the Go beam yet, and the bash beam isn't beside it; run beam\n",
			strings.Join(b.argv, " "))
		// The log's line: the command's words only, never its arguments (a file, a link)
		b.logErr = "the command isn't in the Go beam yet, and the bash beam isn't beside it"
		return 127
	}
	var env []string
	for _, kv := range b.env {
		if !strings.HasPrefix(kv, "BEAM_SCRIPT=") && !strings.HasPrefix(kv, "BEAM_STARTED_AS=") && !strings.HasPrefix(kv, "BEAM_CORE_DECLINED=") &&
			!strings.HasPrefix(kv, "BEAM_LOG_START=") {
			env = append(env, kv)
		}
	}
	// The bash beam's log line counts from here
	env = append(env, "BEAM_CORE_DECLINED="+reason, fmt.Sprintf("BEAM_LOG_START=%d", b.start.UnixMicro()))
	err := handOver(script, b.argv, env)
	fmt.Fprintf(b.stderr, "beam: can't run %s: %v\n", script, err)
	return 127
}

// options reads beam's options before the command, as the bash beam does; ok is false
// for one it would refuse (a missing value), which it then says itself.
func (b *beam) options(args []string) (rest []string, ok bool) {
	b.wantTV = os.Getenv("BEAM_TV")
	b.wantSp = os.Getenv("BEAM_SPEAKER")
	if b.wantSp == "" {
		b.wantSp = os.Getenv("BEAM_SONOS")
	}
	for len(args) > 0 {
		a := args[0]
		switch {
		case a == "-t" || a == "--tv" || a == "-s" || a == "--speaker" || a == "--sonos":
			if len(args) < 2 {
				return nil, false
			}
			if a == "-t" || a == "--tv" {
				b.wantTV = args[1]
			} else {
				b.wantSp = args[1]
			}
			args = args[2:]
		case strings.HasPrefix(a, "--tv="):
			b.wantTV, args = a[len("--tv="):], args[1:]
		case strings.HasPrefix(a, "--speaker=") || strings.HasPrefix(a, "--sonos="):
			b.wantSp, args = a[strings.IndexByte(a, '=')+1:], args[1:]
		default:
			return args, true
		}
	}
	return args, true
}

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

// goKinds are the kinds of TV the Go beam drives, and the commands it does for each (nil:
// all of them, but its notYet); any other kind, or command, goes to the bash beam. A kind
// joins once its driver is in, with the commands it doesn't do yet still declined to bash.
var goKinds = map[string]map[op]bool{
	"lg": nil,
	// Samsung (Go core phase 3): all but devmode (LG's alone, said so before these: run) and
	// youtube search, whose --on-tv the bash beam refuses for any TV but LG's
	"samsung": {opStatus: true, opStatusJSON: true, opOn: true, opOff: true, opVol: true, opMute: true,
		opUnmute: true, opPipe: true, opRemote: true, opApp: true, opClose: true, opInput: true, opKey: true,
		opNotify: true, opAppsAll: true, opOpen: true, opType: true, opGridType: true, opShot: true,
		opPeek: true, opMedia: true, opPair: true, opYoutube: true,
		// beam tv <command>
		opTVStatus: true, opTVApps: true, opTVScreen: true, opTVHost: true, opTVCast: true, opTVHelp: true,
		opTVUnknown: true},
	// Android TV (Go core phase 5): all but youtube search and devmode, as Samsung. What it
	// can't do is said by name (voice.refuses)
	"androidtv": {opStatus: true, opStatusJSON: true, opToolStatus: true, opOn: true, opOff: true, opVol: true,
		opMute: true, opUnmute: true, opPipe: true, opRemote: true, opApp: true, opClose: true, opInput: true,
		opKey: true, opAppsAll: true, opOpen: true, opType: true, opShot: true, opPeek: true, opMedia: true,
		opPair: true, opYoutube: true, opToolHelp: true, opToolCommand: true, opTVApps: true, opTVYtsearch: true,
		opTVForeground: true, opTVHost: true, opTVCast: true, opTVPlaying: true, opTVSeek: true},
	// Google Cast (#101): all a Cast device can do, and the rest said as the bash beam said
	// it (voice.wrapper), but its notYet
	"chromecast": nil,
	// A TV set up for casting only (kind dlna): status, vol, mute, unmute and host, and the
	// rest said as the bash beam said it (voice.wrapper), but its notYet
	"dlna": nil,
	// HDMI-CEC (#102): all a cec TV can do; what it can't is said by name (voice.refuses), and
	// off Linux that it needs Linux (device.Supporter)
	"cec": {opStatus: true, opStatusJSON: true, opToolStatus: true, opOn: true, opOff: true, opVol: true,
		opMute: true, opUnmute: true, opInput: true, opKey: true, opMedia: true, opAppsAll: true, opPipe: true,
		opRemote: true, opToolHelp: true, opToolCommand: true},
}

// notYet are the commands Go hands back to the bash beam for a kind whose goKinds entry
// is nil (all the rest): what the bash beam says itself.
var notYet = map[string][]op{} // none now: beam youtube search is Go's for every kind (searchAnywhere)

// inGo says whether the Go beam does o for a kind of TV.
func inGo(kind string, o op) bool {
	ops, ok := goKinds[kind]
	return ok && (ops == nil && !slices.Contains(notYet[kind], o) || ops[o])
}

// toWrapper says whether the bash beam passed o to the TV's function ($TV): what it
// didn't (apps --all, status --json, ...) the function never saw.
func toWrapper(o op) bool {
	switch o {
	case opStatusJSON, opAppsAll, opDevmode, opYoutubeSearch:
		return false
	}
	return true
}

// toolKinds are the kinds whose beam tv <command> Go does, as the TV's tool did it
// (parseTool): for the others the bash beam still runs the tool.
var toolKinds = map[string]bool{"lg": true, "samsung": true, "androidtv": true, "cec": true, "chromecast": true,
	"dlna": true}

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

// parseTool is the command Go does for beam tv <words> on a kind in toolKinds (the TV's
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

// isScene says whether ~/.config/beam/scenes/<word> is a scene (a file, as [[ -f ]]).
func isScene(word string) bool {
	st, err := os.Stat(filepath.Join(config.ConfigDir(), "scenes", word))
	return err == nil && st.Mode().IsRegular()
}

func (b *beam) run(ctx context.Context, args []string) int {
	words, ok := b.options(args)
	b.words = words
	if !ok {
		return b.declined()
	}
	if adaptersForm(words) { // before BEAM_NO_CORE and the settings: it needs neither
		return b.adapters(ctx, words[1:])
	}
	if b.mcpForm(words) {
		return b.mcp(ctx)
	}
	if len(words) > 0 && words[0] == sleeptimer.Hidden { // nor has the bash beam this
		return b.sleepHidden(ctx, words[1:])
	}
	if len(words) > 0 && (words[0] == appNameHidden || words[0] == searchHidden) {
		return b.forBash(ctx, words)
	}
	if len(words) > 0 && words[0] == "mpris" { // the media keys: beam-core's alone (mpris.go)
		return b.mpris(words[1:])
	}
	if os.Getenv("BEAM_NO_CORE") != "" {
		return b.declined()
	}
	if len(words) == 2 && words[0] == "--complete" {
		return b.complete(words[1])
	}
	if code, done := b.own(words); done { // the settings and the log (settings.go, logs.go)
		return code
	}
	snapshot, err := config.ReadDispatchSettings()
	if err != nil || config.NeedsMigration() || snapshot.Expands {
		return b.declined()
	}
	s := snapshot.Values
	b.settings = s
	// beam <tv> <command>: a TV's name (or a unique prefix of one) before the command,
	// when the word isn't a command or a scene
	if len(words) > 1 && !isBashCommand(words[0]) && !isScene(words[0]) {
		if name, ok := config.TVNamed(words[0], s); ok {
			b.wantTV, words = name, words[1:]
		}
	}
	b.words = words
	if len(words) > 0 && words[0] == "scenes" { // before the TV: it needs none, nor one that's there
		return b.listScenes()
	}
	if adaptersForm(words) { // beam desk adapters: the computer's, whatever the TV
		return b.adapters(ctx, words[1:])
	}
	if len(words) > 0 && words[0] == "mpris" { // beam living mpris: the media keys, for that TV
		return b.mpris(words[1:])
	}
	o, rest := parse(words)
	// beam tv <command> but on and off (beam's own, for every kind): below, by kind
	toolCmd := tvForm(words) && !tvOnOff(words)
	screenCmd := screenForm(words)
	casterCmd := len(words) > 0 && (words[0] == "cast" || words[0] == "seek" || words[0] == "gui")
	if casterCmd && !snapshot.Plain {
		// Only dispatch with the settings we validated when selecting the TV.
		return b.declined()
	}
	// beam <scene>, or a word that's neither a command nor a scene: said once the TV and the
	// speaker are worked out, as the bash beam does. (beam youtube alone, with a scene called
	// youtube, runs it)
	scene := o == opNone && !toolCmd && !screenCmd && len(words) > 0 &&
		(!isBashCommand(words[0]) || words[0] == "youtube" && len(words) == 1)
	own := ownCommand(words) // beam help, beam menu: for any TV, once the settings are read
	if o == opNone && !toolCmd && !screenCmd && !casterCmd && !scene && own == "" {
		return b.declined()
	}
	tv, err := config.ResolveTV(b.wantTV, s)
	if err != nil {
		// A TV that isn't there (a LookupError, its only error): the bash beam says so before
		// any command (tvcommon env), a scene's too, and before a speaker that isn't there
		fmt.Fprintf(b.stderr, "beam: %s\n", err)
		var lookup config.LookupError
		if errors.As(err, &lookup) {
			b.logErr = lookup.ForLog() // the log's line doesn't list the TVs there are
		}
		return 2
	}
	if b.inScene {
		b.wantTV = b.sceneTV
	}
	// With no -s and none in the environment, the bash beam's resolution sees the speaker
	// the config (or the learned file) names, as it has sourced them by then
	wantSp := b.wantSp
	if wantSp == "" {
		wantSp = s.Value("BEAM_SPEAKER")
	}
	if wantSp == "" {
		wantSp = s.Value("BEAM_SONOS")
	}
	kind := ""
	if tv != nil {
		kind = tv.Value("kind")
	}
	spk, err := config.ResolveSpeaker(wantSp, tv, s, false)
	if err != nil {
		// A speaker that isn't there: the bash beam says so before any command (tvcommon
		// env), whatever the command and the TV
		var lookup config.LookupError
		if errors.As(err, &lookup) {
			fmt.Fprintf(b.stderr, "beam: %s\n", strings.Trim(err.Error(), "'"))
			b.logErr = lookup.ForLog() // nor the speakers
			return 2
		}
		return b.declined()
	}
	if !tvKinds[kind] { // a kind there isn't: said before any command, a scene's too
		fmt.Fprintf(b.stderr, "beam: TV '%s' has an unknown kind '%s' (lg, samsung, androidtv, chromecast, dlna or cec)\n",
			tv.Value("name"), kind)
		return 1
	}
	if own != "" {
		b.logAs = "beam"
		if own == "help" {
			return b.help()
		}
		return b.menu(words[1:])
	}
	if scene {
		return b.sceneOrUnknown(ctx, words[0], tv)
	}
	if casterCmd {
		for _, key := range snapshot.Environment.Keys() {
			os.Setenv(key, snapshot.Environment.Value(key))
		}
		b.exportSelection(tv)
		return b.casterWords(ctx, words)
	}
	// beam youtube search, listed here, needs no TV; on the TV's screen, an LG TV's alone
	if o == opYoutubeSearch && (!slices.Contains(rest, "--on-tv") || kind != "" && kind != "lg") {
		if b.export(tv) != nil {
			return b.declined()
		}
		return b.searchAnywhere(ctx, rest, kind)
	}
	if screenCmd { // whatever the TV: the desktop's half is the same for them all
		if b.export(tv) != nil {
			return b.declined()
		}
		return b.screenOn(ctx, words, tv)
	}
	// The speaker's commands need no TV of Go's kind, nor any TV: beam sonos, and vol, mute
	// and unmute with a speaker (one with an address: without, they're the TV's)
	spkCfg, hasSpeaker := speakerOf(spk)
	if o == opSonos || hasSpeaker && (o == opVol || o == opMute || o == opUnmute) {
		if err := b.export(tv); err != nil {
			return b.declined()
		}
		if o == opSonos {
			return b.sonos(ctx, rest, spk)
		}
		c, ok := b.openSpeaker(spkCfg)
		if !ok {
			return b.declined()
		}
		if o == opVol {
			return c.vol(ctx, rest)
		}
		return c.mute(ctx, o == opMute)
	}
	// The rest is the TV's, whatever speaker is linked (beam tv vol, and the pipe's and the
	// remote's volume keys), but for beam status, which has a line for the speaker too. Go has
	// the kinds in goKinds (none set up is an LG TV, as in the bash beam: LGTV_HOST, or mDNS,
	// finds it).
	// beam devmode is an LG TV's, whatever the current TV: renew with no TV named renews
	// every LG TV's token, and the rest is said to be LG's alone (devmode)
	if o == opDevmode && kind != "" && kind != "lg" {
		if err := b.export(tv); err != nil {
			return b.declined()
		}
		return (&command{beam: b, tv: tv.Value("name"), kind: kind}).devmode(ctx, rest)
	}
	if _, ok := goKinds[kind]; kind != "" && !ok {
		return b.declined()
	}
	// beam tv <command>: for a kind in toolKinds, its tool's, as the tool ran it (parseTool);
	// for the others, its tool's still, in bash
	tk := kind
	if tk == "" {
		tk = "lg"
	}
	if toolCmd {
		if !toolKinds[tk] {
			return b.declined()
		}
		o, rest = parseTool(tk, words[1:])
	}
	verb := words[0]
	if tvForm(words) { // beam tv alone isn't a command called tv: the tool's help, by kind
		verb = ""
		if len(words) > 1 {
			verb = words[1]
		}
	}
	toolVerb := toolCmd || reachesTool(o)
	refused := false
	if toolVerb {
		_, _, refused = voiceOf(kind).refuses(verb)
	}
	if !refused && (o == opNone || kind != "" && !inGo(kind, o)) {
		return b.declined()
	}
	if err := b.export(tv); err != nil {
		return b.declined()
	}
	cfg := device.Config{Kind: "lg"}
	if kind != "" {
		cfg = device.Config{Name: tv.Value("name"), Kind: kind, Host: tv.Value("host"), Fields: map[string]string{}}
		for _, k := range tv.Keys() {
			cfg.Fields[k] = tv.Value(k)
		}
	}
	drv, err := device.Open(cfg)
	if err != nil {
		return b.declined()
	}
	tvName := ""
	if tv != nil {
		tvName = tv.Value("name")
	}
	c := &command{beam: b, drv: drv, tv: tvName, kind: kind, spk: spk}
	return c.dispatch(ctx, o, rest, tv, verb, toolVerb)
}

// dispatch runs the command o for the TV c has open, once nothing about its kind refuses it:
// where it runs (device.Supporter: HDMI-CEC needs Linux), then, when the command is the TV's
// tool's (toolVerb), what that tool refused by its name (verb) alone, whatever its arguments
// ("can't open apps", "unknown command 'dance'"), then what the bash beam's function for the
// kind (voice.wrapper) didn't pass on.
func (c *command) dispatch(ctx context.Context, o op, rest []string, tv *config.Dict, verb string, toolVerb bool) int {
	v := c.voice()
	if toolVerb {
		// (beam status says it itself, and exits 0, as for any TV that doesn't answer)
		if s, ok := c.drv.(device.Supporter); ok && o != opToolHelp && o != opStatus {
			if err := s.Supported(); err != nil {
				return c.say(err)
			}
		}
		if cant, msg, refused := v.refuses(verb); refused && cant != "" {
			return c.cantDo(cant)
		} else if refused {
			v.say(c.stderr, msg)
			return 1
		}
	}
	if v.wrapper != "" && toWrapper(o) {
		// The bash beam's function for this kind wanted an address first,
		// then said what it didn't pass on to the tool
		if c.drv.Info().Host == "" {
			fmt.Fprintf(c.stderr, "beam: set BEAM_TV_HOST=<%s> in %s (or run: beam setup)\n",
				or(v.noHost, "ip"), filepath.Join(config.ConfigDir(), "config"))
			return 1
		}
		if !v.wraps[verb] {
			fmt.Fprintf(c.stderr, "beam: "+v.wrapper+"\n", c.tv, verb)
			return 1
		}
	}
	if !stoppable[c.kind] {
		return c.signalled(ctx, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
	}
	return c.stoppably(ctx, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
}

// signalled runs do, a TV command, so that a Ctrl-C, a SIGTERM or a SIGHUP that it doesn't catch
// itself still leaves its line in the log, as the bash beam's last act (tvcommon.py's supervise)
// wrote it: exit 130, 143 or 129, "stopped by a signal". beam then ends by the signal at once,
// as the tool supervise ran did, so what the command was waiting to do (its turn to mute, say)
// isn't done. A command that catches the signal itself (untilSignal: pipe, remote, pair, ...)
// does as it says, and a moment a driver holds signals back for (device.HoldSignals: Android
// TV's Info key, held down) is waited for. One ignored since beam started (nohup, a script's
// `beam ... &`) stays ignored.
func (c *command) signalled(ctx context.Context, do func(context.Context) int) int {
	ch := make(chan os.Signal, 1)
	notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(ch)
	done := make(chan int, 1)
	go func() { done <- do(ctx) }()
	select {
	case code := <-done:
		return code
	case sig := <-ch:
		catchers.Lock()
		theirs := handTo(sig) // the command's own to say, the next signals too
		catchers.Unlock()
		if theirs {
			signal.Stop(ch)
			return <-done
		}
		for device.SignalsHeld() {
			time.Sleep(20 * time.Millisecond)
		}
		return c.stoppedBy(sig.(syscall.Signal))
	}
}

// stoppably runs do until it ends, or a signal ends it and then beam. Whoever read beam's
// stdout or stderr having gone counts as a SIGPIPE.
//
// A SIGPIPE itself says nothing: caught, it comes for a write to any pipe, a cec-client that
// has ended included. So it's only kept from killing beam, and the failed write to stdout or
// stderr (readerGone) is what counts.
func (b *beam) stoppably(ctx context.Context, do func(context.Context) int) int {
	return b.stoppablyThen(ctx, func(reset func()) { reset() }, do)
}

// stoppablyThen is stoppably, with what untilSignalThen does at the first signal.
func (b *beam) stoppablyThen(ctx context.Context, first func(reset func()), do func(context.Context) int) int {
	ctx, catching := untilSignalThen(ctx, first, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer catching.stop()
	pipes := make(chan os.Signal, 1) // never read
	signal.Notify(pipes, syscall.SIGPIPE)
	defer signal.Stop(pipes)
	stdout, stderr := b.stdout, b.stderr
	b.stdout, b.stderr = readerGone{stdout, catching.gone}, readerGone{stderr, catching.gone}
	defer func() { b.stdout, b.stderr = stdout, stderr }()
	code := do(ctx)
	catching.last()
	if ctx.Err() != nil {
		return b.stopped(ctx)
	}
	return code
}

// stoppable are the kinds whose sessions give up when ctx is done, and must be closed so:
// HDMI-CEC's holds cec-client, which would keep the adapter if beam ended without
// stopping it (it runs in a session of its own, where the terminal's Ctrl-C doesn't reach
// it). Their commands run until a signal that ends beam (untilSignal).
var stoppable = map[string]bool{"cec": true}

// do runs the command o for this TV.
func (c *command) do(ctx context.Context, o op, rest []string, tv *config.Dict) int {
	switch o {
	case opStatus:
		return c.status(ctx)
	case opStatusJSON:
		return c.statusJSON(ctx, tv)
	case opToolStatus:
		if _, ok := c.tvStatus(ctx, c.stdout, c.stderr); !ok {
			return 1
		}
		return 0
	case opToolHelp:
		h := c.voice().help
		if h == "" {
			return c.declined()
		}
		fmt.Fprintln(c.stdout, h)
		return 0
	case opToolCommand: // rest: the tool's command first
		t, ok := c.drv.(device.ToolCommander)
		if !ok {
			return c.declined()
		}
		if w, ok := c.drv.(device.Prompter); ok {
			w.PromptTo(c.stderr)
		}
		if err := t.ToolCommand(ctx, rest[0], rest[1:], c.stdout); err != nil {
			return c.say(err)
		}
		return 0
	case opOn:
		return c.on(ctx)
	case opOff:
		return c.off(ctx)
	case opVol:
		return c.vol(ctx, rest)
	case opMute:
		return c.mute(ctx, true)
	case opUnmute:
		return c.mute(ctx, false)
	case opPipe:
		return c.pipe(ctx)
	case opRemote:
		return c.remote(ctx)
	case opApp:
		return c.app(ctx, rest)
	case opClose:
		return c.closeApp(ctx, rest)
	case opInput:
		return c.input(ctx, rest)
	case opKey:
		return c.key(ctx, rest)
	case opNotify:
		return c.notify(ctx, rest)
	case opAppsAll:
		return c.appsAll(ctx, slices.Contains(rest, "--json"))
	case opOpen:
		return c.open(ctx, rest)
	case opType:
		return c.typeText(ctx, rest)
	case opGridType:
		return c.gridType(ctx, rest)
	case opShot:
		return c.shot(ctx, rest)
	case opPeek:
		return c.peek(ctx, rest)
	case opMedia:
		return c.media(ctx, rest[0])
	case opPair:
		return c.pair(ctx, rest)
	case opDevmode:
		return c.devmode(ctx, rest)
	case opYoutube:
		return c.youtube(ctx, rest)
	case opYoutubeSearch:
		return c.youtubeSearch(ctx, rest)
	case opTVStatus:
		return c.tvStatusOnly(ctx)
	case opTVDevmode: // this TV's, never every LG TV's (beam devmode renew does that)
		return c.devmodeOn(ctx, c.drv, rest)
	case opTVApps:
		return c.tvApps(ctx, rest)
	case opTVYtsearch:
		return c.tvYtsearch(ctx, rest)
	case opTVForeground:
		return c.foreground(ctx)
	case opTVScreen:
		return c.screen(ctx, rest)
	case opTVHost:
		return c.host(ctx)
	case opTVCast:
		return c.tvCast(rest)
	case opTVPlaying:
		return c.playing(ctx, rest)
	case opTVSeek:
		return c.seek(ctx, rest)
	case opTVHelp:
		return c.tvHelp()
	case opTVUnknown:
		return c.tvUnknown(rest)
	}
	return c.declined()
}

// expands says whether the learned file or the config has a $ or a backtick: the bash beam sources them
// in order, each line seeing what the lines before it set, and reads its settings after;
// rather than do that here, Go leaves such a setup to it.
func expands() bool {
	for _, f := range []string{config.LearnedFile(), config.ConfigFile()} {
		if b, err := os.ReadFile(f); err == nil && bytes.ContainsAny(b, "$`") {
			return true
		}
	}
	return false
}

// export sets what the bash beam exports to the programs it runs: every setting in the
// learned file and then the config (set -a), the speaker picked, and the TV picked.
func (b *beam) export(tv *config.Dict) error {
	for _, f := range []string{config.LearnedFile(), config.ConfigFile()} {
		d, err := config.ReadSettings(f)
		if err != nil {
			return err
		}
		for _, k := range d.Keys() {
			os.Setenv(k, d.Value(k))
		}
	}
	b.exportSelection(tv)
	return nil
}

func (b *beam) exportSelection(tv *config.Dict) {
	if b.wantSp != "" {
		os.Setenv("BEAM_SPEAKER", b.wantSp)
		os.Setenv("BEAM_SONOS", b.wantSp)
	}
	if tv == nil {
		tv = config.NewDict()
	}
	os.Setenv("BEAM_TV", tv.Value("name"))
	os.Setenv("BEAM_TV_KIND", tv.Value("kind"))
	os.Setenv("BEAM_TV_HOST", tv.Value("host"))
}
