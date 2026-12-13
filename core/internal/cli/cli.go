// Package cli is the Go beam: the command line, which device a command goes to, and
// what beam prints. It's built up a step at a time beside the bash beam (.local/bin/beam),
// which runs it for the commands it has and takes back the rest:
//
//	beam status [--json], beam on, beam off, beam vol [N|up|down], beam mute, beam unmute
//	(and beam tv on, beam tv off), beam pipe and beam remote, on an LG TV with no
//	speaker linked; beam app, close, input, key, notify, apps --all [--json], open, type,
//	gridtype, shot, peek, play, pause, stop, ff, rew, pair, devmode, youtube <url|id> and
//	youtube search [--on-tv] on an LG TV, speaker or not; the same on a Samsung TV (the
//	same rule for a speaker) but devmode, youtube search and beam pair <address>; on an
//	Android TV but devmode and youtube search, and its beam tv [<command>] too; beam
//	status [--json], on, vol, mute, unmute, play, pause, stop and youtube <url|id> (beam tv
//	<them> too) on a Google Cast device, with what it can't do said as the bash beam said it;
//	and beam vol, mute and unmute through a Sonos, and beam sonos
//	volume|relative_volume|mute|playback, for any TV or none (speaker.go); and beam adapters
//	[--json], with no TV at all (adapters.go)
//
// Anything else (another kind of TV, another kind of speaker, status or a remote with a
// speaker linked, a sleep timer, a command that isn't here yet, settings it can't read)
// goes back to the bash beam unchanged: Go hands over with BEAM_CORE_DECLINED=1 set,
// and the bash beam never hands it to Go again. What Go does, it prints exactly as the
// bash beam prints it, held to that by the contract tests (tests/contract/test_beam_lg.py,
// test_beam_speakers.py, test_beam_chromecast.py, ...), which run both.
package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/androidtv"  // registers the androidtv driver
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/cec"        // registers the cec driver
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/chromecast" // registers the chromecast driver
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/lg"         // registers the lg driver
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/samsung"    // registers the samsung driver
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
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
	stdout, stderr io.Writer
	wantTV, wantSp string
	settings       *config.Dict
	pythonExe      string // BEAM_PYTHON as it came, before the config is exported (as the bash beam's PYTHON)
	start          time.Time
	words          []string // the command, past the options and a TV's name: for the log's line
	logErr         string   // the error for the log's line, when stderr's names what mustn't be logged
	half           bool     // beam-core tv: the bash beam's TV half, which never hands back (TV)
}

// Main runs beam with its arguments (without the program name) and returns the exit code.
func Main(args []string) int {
	start := time.Now()
	errs := &beamlog.LastLine{W: os.Stderr}
	b := &beam{argv: args, env: os.Environ(), script: os.Getenv("BEAM_SCRIPT"), stdout: os.Stdout, stderr: errs,
		pythonExe: os.Getenv("BEAM_PYTHON"), start: start}
	os.Unsetenv("BEAM_SCRIPT")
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
	beamlog.Command(name, code, time.Since(start), lastErr, quiet)
	return code
}

// declined hands the command to the bash beam: it isn't one Go has yet, or not for this TV.
func (b *beam) declined() int {
	if b.half {
		fmt.Fprintf(b.stderr, "beam: beam-core tv can't do %s\n", strings.Join(b.argv, " "))
		return 2
	}
	script := b.script
	if script == "" { // run by hand: the bash beam beside this program, if it's there
		if exe, err := os.Executable(); err == nil {
			if exe, err = filepath.EvalSymlinks(exe); err == nil {
				script = filepath.Join(filepath.Dir(exe), "beam")
			}
		}
	}
	if st, err := os.Stat(script); script == "" || err != nil || st.IsDir() {
		fmt.Fprintf(b.stderr, "beam: %s isn't in the Go beam yet, and the bash beam isn't beside it; run beam\n",
			strings.Join(b.argv, " "))
		// The log's line: the command's words only, never its arguments (a file, a link)
		b.logErr = "the command isn't in the Go beam yet, and the bash beam isn't beside it"
		return 127
	}
	var env []string
	for _, kv := range b.env {
		if !strings.HasPrefix(kv, "BEAM_SCRIPT=") && !strings.HasPrefix(kv, "BEAM_CORE_DECLINED=") &&
			!strings.HasPrefix(kv, "BEAM_LOG_START=") {
			env = append(env, kv)
		}
	}
	// The bash beam's log line counts from here
	env = append(env, "BEAM_CORE_DECLINED=1", fmt.Sprintf("BEAM_LOG_START=%d", b.start.UnixMicro()))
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
	// Samsung (Go core phase 3): all but devmode (LG's alone, said so by the bash beam) and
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
	// Google Cast (Go core phase 6, part 3): everything chromecast_tv took, the rest said
	// as it said it, but its notYet
	"chromecast": nil,
	// HDMI-CEC (#102): all a cec TV can do; what it can't is said by name (voice.refuses), and
	// off Linux that it needs Linux (device.Supporter)
	"cec": {opStatus: true, opStatusJSON: true, opToolStatus: true, opOn: true, opOff: true, opVol: true,
		opMute: true, opUnmute: true, opInput: true, opKey: true, opMedia: true, opAppsAll: true, opPipe: true,
		opRemote: true, opToolHelp: true, opToolCommand: true},
}

// notYet are the commands Go hands back to the bash beam for a kind whose goKinds entry
// is nil (all the rest), as its driver doesn't do them yet.
var notYet = map[string][]op{"chromecast": {opDevmode, opYoutubeSearch}}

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
var toolKinds = map[string]bool{"lg": true, "samsung": true, "androidtv": true, "cec": true, "chromecast": true}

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
		case "chromecast":
			return opNone, nil // chromecast_tv's own, in bash
		}
		return opToolHelp, nil
	}
	if kind == "samsung" {
		return parseSamsung(words)
	}
	if kind == "androidtv" {
		return parseAndroidTV(words)
	}
	if kind == "chromecast" { // chromecast_tv: beam's own words, but for these
		switch words[0] {
		case "tv", "status", "apps", "devmode": // the function's own, not beam's
			return opNone, nil
		case "youtube": // one argument, whatever it is (search too)
			return opYoutube, words[1:]
		}
		return parse(words)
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

// pipeless are the kinds whose driver has no pipe (no Piper, nor beam's own): beam pipe
// says they can't, speaker or not, rather than go to the bash beam (Samsung's said
// "unknown command" there, #98's Q2).
var pipeless = map[string]bool{"samsung": true}

// speakerless says whether Go does o only for a TV with no speaker linked: the speaker's
// side of these (status, volume, and the remotes' volume keys) is still the bash beam's,
// but for beam vol, mute and unmute through a Sonos, which run does before it asks this.
// What's left of volume here is beam tv vol (the TV's tool's) and a speaker with no
// address.
func speakerless(o op) bool {
	switch o {
	case opStatus, opStatusJSON, opVol, opMute, opUnmute, opPipe, opRemote:
		return true
	}
	return false
}

// sleepTimer says whether off's arguments set or cancel a sleep timer (the bash beam's).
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
		if len(args) == 0 && isScene("youtube") { // a scene from before this was a command: bash runs it
			return opNone, nil
		}
		return opYoutube, args
	case "sonos":
		return opSonos, args
	case "apps": // only --all: plain beam apps is the favourites (tvapps.py), in bash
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
	if os.Getenv("BEAM_NO_CORE") != "" {
		return b.declined()
	}
	s, err := config.Settings()
	if err != nil || config.NeedsMigration() || expands() {
		return b.declined()
	}
	b.settings = s
	// beam <tv> <command>: a TV's name (or a unique prefix of one) before the command,
	// when the word isn't a command or a scene
	if len(words) > 1 && !isBashCommand(words[0]) && !isScene(words[0]) {
		if name, ok := config.TVNamed(words[0], s); ok {
			b.wantTV, words = name, words[1:]
		}
	}
	b.words = words
	if adaptersForm(words) { // beam desk adapters: the computer's, whatever the TV
		return b.adapters(ctx, words[1:])
	}
	o, rest := parse(words)
	// beam tv <command> but on and off (beam's own, for every kind): below, by kind
	toolCmd := tvForm(words) && !tvOnOff(words)
	if o == opNone && !toolCmd {
		return b.declined()
	}
	tv, err := config.ResolveTV(b.wantTV, s)
	if err != nil {
		return b.declined()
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
			return 2
		}
		return b.declined()
	}
	// The speaker's commands need no TV of Go's kind, nor any TV: beam sonos, and vol, mute
	// and unmute with a speaker (one with an address: without, they're the TV's)
	spkCfg, hasSpeaker := speakerOf(spk)
	if tvKinds[kind] && (o == opSonos || hasSpeaker && (o == opVol || o == opMute || o == opUnmute)) {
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
	// Go has the kinds in goKinds (none set up is an LG TV, as in the bash beam: LGTV_HOST,
	// or mDNS, finds it). The rest of the speaker's side (status, the remotes) stays in bash
	// for now.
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
	// beam tv vol, mute and status on an LG, Samsung, Android or HDMI-CEC TV are the TV's own,
	// whatever speaker is linked, and so was beam tv vol on a Google Cast device, chromecast_tv's
	// (wrapper); a kind with no pipe says so, speaker or not
	if spk != nil && speakerless(o) && !(toolCmd && (halfKinds[tk] || tk == "androidtv" || voiceOf(kind).wrapper != "")) &&
		!(o == opPipe && pipeless[kind]) {
		return b.declined()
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
	c := &command{beam: b, drv: drv, tv: tvName, kind: kind}
	return c.dispatch(ctx, o, rest, tv, verb, toolVerb)
}

// dispatch runs the command o for the TV c has open, once nothing about its kind refuses it:
// where it runs (device.Supporter: HDMI-CEC needs Linux), then, when the command is the TV's
// tool's (toolVerb), what that tool refused by its name (verb) alone, whatever its arguments
// ("can't open apps", "unknown command 'dance'"), then what the bash beam's function for the
// kind (chromecast_tv) didn't pass on.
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
		// The bash beam's function for this kind (chromecast_tv) wanted an address first,
		// then said what it didn't pass on to the tool
		if c.drv.Info().Host == "" {
			fmt.Fprintf(c.stderr, "beam: set BEAM_TV_HOST=<ip> in %s (or run: beam setup)\n",
				filepath.Join(config.ConfigDir(), "config"))
			return 1
		}
		if !v.wraps[verb] {
			fmt.Fprintf(c.stderr, "beam: "+v.wrapper+"\n", c.tv, verb)
			return 1
		}
	}
	if !stoppable[c.kind] {
		return c.do(ctx, o, rest, tv)
	}
	ctx, stop, caught := untilStopped(ctx)
	defer stop()
	code := c.do(ctx, o, rest, tv)
	if sig := caught(); sig != 0 {
		return 128 + sig
	}
	return code
}

// stoppable are the kinds whose sessions give up when ctx is done, and must be closed so:
// HDMI-CEC's holds cec-client, which would keep the adapter if beam ended without
// stopping it (it runs in a session of its own, where the terminal's Ctrl-C doesn't reach
// it). Their commands run until a signal that ends beam (untilStopped).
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
	return nil
}
