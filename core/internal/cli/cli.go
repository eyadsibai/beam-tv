// Package cli implements beam's command line, device selection and output.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/androidtv"  // registers the androidtv driver
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/cec"        // registers the cec driver
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/chromecast" // registers the chromecast driver
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/dlnatv"     // registers the dlna driver
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/lg"         // registers the lg driver
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/samsung"    // registers the samsung driver
	"github.com/eyadsibai/rimokon/core/internal/planning"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/sleeptimer"
	"github.com/eyadsibai/rimokon/core/internal/version"
)

// commandWords contains every public command, so a command is never taken for a TV name.
var commandWords = []string{"", "-h", "--help", "help", "version", "--version", "settings", "setup", "discover", "tvs", "speakers", "scenes",
	"use", "link", "forget", "status", "explain", "tv", "on", "off", "apps", "sonos", "vol", "volume", "mute", "unmute",
	"pipe", "remote", "app", "close", "input", "key", "notify", "alert", "open", "type", "gridtype", "shot", "peek",
	"play", "pause", "stop", "ff", "rew", "pair", "cast", "seek", "videos", "library", "gui", "screen", "headless", "devmode", "wait-tv", "firewall",
	"mpris", "menu", "web", "doctor", "mcp", "youtube", "logs", "log", "adapters", "test-screen"}

func isCommand(word string) bool {
	for _, c := range commandWords {
		if c == word {
			return true
		}
	}
	return false
}

// beam is one run of the Go beam.
type beam struct {
	env            []string // the original environment, for independent scene commands
	executable     string   // resolved path of the program running beam
	startedAs      string   // invocation path, which may be a symlink that survives upgrades
	serves         bool     // it runs until it's stopped: a signal is how it ends, and no error
	stdout, stderr io.Writer
	wantTV, wantSp string
	windowKind     string // the kind of the TV a window command names (window.go)
	windowDefault  string // the default TV a new window app starts on, when none is named
	explicitTV     string // the literal TV selector passed on the command line, before prefix matching
	explicitTVSet  bool   // an explicit selector may be empty
	// A scene's line for the scene's TV (BEAM_SCENE_TV, from sceneLine): sceneTV is the TV the
	// scene was told, none for the current one, which its commands go by once BEAM_TV's found
	inScene  bool
	sceneTV  string
	scenes   []string // the scenes this runs in, outermost first: BEAM_SCENES
	settings *config.Dict
	words    []string       // the command, past the options and a TV's name: for the log's line
	logErr   string         // the error for the log's line, when stderr's names what mustn't be logged
	endBy    syscall.Signal // the signal Main ends this process by, when one stopped the command
	logAs    string         // the component of the log's line ("": beam-core; "-": no line)
	undo     *undoable      // beam setup's, while a TV is half set up
}

// Main runs beam with its arguments (without the program name) and returns the exit code.
func Main(args []string) int {
	start := time.Now()
	args = sleepFiring(args)
	errs := &rimokonlog.LastLine{W: os.Stderr}
	b := &beam{env: os.Environ(), executable: executablePath(), startedAs: invocationPath(), stdout: os.Stdout, stderr: errs}
	// A scene's line has both (sceneLine); BEAM_SCENE_TV alone is ignored.
	b.sceneTV, b.inScene = os.LookupEnv("BEAM_SCENE_TV")
	_, tvToo := os.LookupEnv("BEAM_TV")
	b.inScene = b.inScene && tvToo
	os.Unsetenv("BEAM_SCENE_TV")
	if s, ok := os.LookupEnv("BEAM_SCENES"); ok { // the scenes this one runs in (sceneLine)
		b.scenes = strings.Split(s, "\n")
		os.Unsetenv("BEAM_SCENES")
	}
	code := b.run(context.Background(), args)
	// Record the command's result with its existing log component.
	name, quiet := rimokonlog.Name(b.words, isScene)
	lastErr := b.logErr
	if lastErr == "" {
		lastErr = strings.TrimPrefix(errs.Last(), naming.Command()+": ") // redacted by rimokonlog
	}
	if b.serves && b.endBy != 0 {
		rimokonlog.Stopped(b.logAs, name, code, time.Since(start))
	} else if b.logAs != "-" {
		rimokonlog.CommandBy(cmp.Or(b.logAs, "beam-core"), name, code, time.Since(start), lastErr, quiet)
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

// executablePath resolves the binary at startup, before its versioned directory can
// be removed during a package upgrade.
func executablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real
	}
	return exe
}

// invocationPath keeps the user's stable beam entry (for example Homebrew's bin/beam).
// The tv-screen entry uses the sibling one, by either name.
func invocationPath() string {
	path, err := exec.LookPath(os.Args[0])
	if err != nil {
		return ""
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return ""
	}
	if filepath.Base(path) == "tv-screen" {
		path = naming.Path(filepath.Dir(path))
	}
	return path
}

func (b *beam) beamPath() string {
	if b.executable != "" {
		return b.executable
	}
	return executablePath()
}

// beamNow is the executable a long-running server should use. A Homebrew upgrade may
// remove its original versioned directory; the stable invocation path still reaches beam.
func (b *beam) beamNow() string {
	self := b.beamPath()
	if _, err := os.Stat(self); err != nil && b.startedAs != "" {
		if _, err := os.Stat(b.startedAs); err == nil {
			return b.startedAs
		}
	}
	return self
}

// options reads global options before the command. A missing value returns false.
func (b *beam) options(args []string) (rest []string, ok bool) {
	b.explicitTV, b.explicitTVSet = "", false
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
				b.wantTV, b.explicitTV, b.explicitTVSet = args[1], args[1], true
			} else {
				b.wantSp = args[1]
			}
			args = args[2:]
		case strings.HasPrefix(a, "--tv="):
			b.wantTV, args = a[len("--tv="):], args[1:]
			b.explicitTV, b.explicitTVSet = b.wantTV, true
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

// isScene says whether ~/.config/beam/scenes/<word> is a scene (a file, as [[ -f ]]).
func isScene(word string) bool {
	st, err := os.Stat(filepath.Join(config.ConfigDir(), "scenes", word))
	return err == nil && st.Mode().IsRegular()
}

func (b *beam) run(ctx context.Context, args []string) int {
	words, ok := b.options(args)
	b.words = words
	if !ok {
		option := args[len(args)-1]
		target := "speaker"
		if option == "-t" || option == "--tv" {
			target = "TV"
		}
		fmt.Fprintf(b.stderr, "%s: %s needs a %s name\n", naming.Command(), option, target)
		return 2
	}
	words = helpWords(words)
	if len(words) > 1 && !isCommand(words[0]) && helpFlag(words[1:]) != "" && isScene(words[0]) {
		return b.sceneHelp()
	}
	if code, done := b.castPlanRequest(ctx, words); done {
		return code
	}
	if alertArgs, ok, err := b.alertWords(words, isScene); ok {
		if alertHelpRequested(alertArgs) {
			fmt.Fprint(b.stdout, helpDetails("alert"))
			return 0
		}
		if err != nil {
			fmt.Fprintln(b.stderr, naming.Command()+": "+err.Error())
			return 2
		}
		snapshot, err := config.ReadDispatchSettings()
		if err != nil {
			return b.failed(err)
		}
		b.settings = snapshot.Values
		return b.alert(ctx, alertArgs, snapshot)
	}
	if len(words) > 0 && words[0] == "explain" {
		return b.explain(words[1:], "")
	}
	if len(words) > 1 && words[1] == "explain" && !isCommand(words[0]) {
		return b.explain(words[2:], words[0])
	}
	if len(words) == 1 && (words[0] == "version" || words[0] == "--version") {
		fmt.Fprintln(b.stdout, "Rimokon "+version.Current())
		return 0
	}
	if code, done := b.commandHelp(words); done {
		return code
	}
	if ownCommand(words) == "help" && config.LegacyPending() != nil {
		return b.help()
	}
	// Help does not need the former settings. Preserve the kind-specific help
	// when a native config is available; with only legacy settings use defaults.
	if len(words) == 2 && config.LegacyPending() != nil {
		if slices.Contains([]string{"-h", "--help", "help"}, words[1]) {
			switch words[0] {
			case "tv":
				fmt.Fprint(b.stdout, tvHelpText)
				return 0
			case "cast":
				return b.casterWords(ctx, words)
			case "wait-tv":
				return b.waitTV(ctx, "", words[1:])
			default:
				if !strings.HasPrefix(words[0], "-") && !isCommand(words[0]) && !isScene(words[0]) {
					return b.help()
				}
			}
		}
		if words[0] == "cast" && words[1] == "quit" {
			return b.casterWords(ctx, words)
		}
	}
	if len(words) == 1 && words[0] == "cast" && config.LegacyPending() != nil {
		return b.casterWords(ctx, words)
	}
	if code, done := b.windowForm(ctx, words); done {
		return code
	}
	if len(words) == 1 && words[0] == "--widget-migrate" {
		return b.widgetMigrate(ctx)
	}
	if len(words) > 0 && words[0] == "--widget-status" {
		if len(words) == 1 {
			return b.widgetStatus(ctx, false)
		}
		if len(words) == 2 && words[1] == "id" {
			return b.widgetStatus(ctx, true)
		}
	}
	if adaptersForm(words) { // does not need settings
		return b.adapters(ctx, words[1:])
	}
	if b.mcpForm(words) {
		return b.mcp(ctx)
	}
	if len(words) > 0 && words[0] == sleeptimer.Hidden { // nor has the bash beam this
		return b.sleepHidden(ctx, words[1:])
	}
	if len(words) > 0 && words[0] == "mpris" {
		return b.mpris(words[1:])
	}
	if len(words) == 2 && words[0] == "--complete" {
		return b.complete(words[1])
	}
	if code, done := b.own(words); done { // the settings and the log (settings.go, logs.go)
		return code
	}
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		// An unreadable config cannot resolve a positional TV name. The
		// requested command's help is still available without selecting it.
		if len(words) > 2 && !isCommand(words[0]) && isCommand(words[1]) && helpFlag(words[1:]) != "" {
			words = helpWords(words[1:])
			if code, done := b.commandHelp(words); done {
				return code
			}
		}
		if tvHelpRequested(words) {
			fmt.Fprint(b.stdout, tvHelpText)
			return 0
		}
		if casterHelpRequested(words) {
			return b.casterWords(ctx, words)
		}
		if ownCommand(words) == "help" {
			return b.help()
		}
		// Upgrades and uninstalls update the menu even if migration is pending.
		// With native settings, retain the usual TV and speaker validation.
		var legacy config.LegacyConfig
		if ownCommand(words) == "menu" && errors.As(err, &legacy) {
			b.logAs = "beam"
			return b.menu(words[1:])
		}
		return b.failed(err)
	}
	s := snapshot.Values
	b.settings = s
	// beam <tv> <command>: a TV's name (or a unique prefix of one) before the command,
	// when the word isn't a command or a scene
	if len(words) > 1 && !isCommand(words[0]) && !isScene(words[0]) {
		if name, ok := config.TVNamed(words[0], s); ok {
			b.explicitTV, b.explicitTVSet = words[0], true
			b.wantTV, words = name, words[1:]
		}
	}
	b.words = words
	words = helpWords(words)
	if code, done := b.commandHelp(words); done {
		return code
	}
	if len(words) > 1 && !isCommand(words[0]) && helpFlag(words[1:]) != "" {
		if isScene(words[0]) {
			return b.sceneHelp()
		}
		return b.noSuchHelp(words[0])
	}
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
	// beam <scene>, or a word that's neither a command nor a scene: said once the TV and the
	// speaker are worked out, as the bash beam does. (beam youtube alone, with a scene called
	// youtube, runs it)
	scene := o == opNone && !toolCmd && !screenCmd && len(words) > 0 &&
		(!isCommand(words[0]) || words[0] == "youtube" && len(words) == 1)
	own := ownCommand(words) // beam help, beam menu: for any TV, once the settings are read
	notifyArgs, notifying := notifyForm(words)
	privateNotification := notifying && notificationFromStdin(notifyArgs)
	if privateNotification {
		_, tvs := config.TVs(s)
		name := strings.TrimPrefix(b.explicitTV, "=")
		if name == "" || tvs[name] == nil {
			fmt.Fprintln(b.stderr, naming.Command()+": notify --stdin needs an explicit, exact TV name (-t NAME)")
			return 2
		}
	}
	tv, err := config.ResolveTV(b.wantTV, s)
	if tvHelpRequested(words) {
		kind := ""
		if err == nil && tv != nil {
			kind = tv.Value("kind")
		}
		fmt.Fprintln(b.stdout, strings.TrimSuffix(tvHelpForKind(kind), "\n"))
		return 0
	}
	if casterHelpRequested(words) {
		if err == nil {
			b.exportSnapshot(snapshot.Environment, tv)
		}
		return b.casterWords(ctx, words)
	}
	if err != nil {
		// A TV that isn't there (a LookupError, its only error): the bash beam says so before
		// any command (tvcommon env), a scene's too, and before a speaker that isn't there
		fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), err)
		var lookup config.LookupError
		if errors.As(err, &lookup) {
			b.logErr = lookup.ForLog() // the log's line doesn't list the TVs there are
		}
		return 2
	}
	if privateNotification && tv == nil && b.wantTV != "" {
		fmt.Fprintln(b.stderr, naming.Command()+": no configured TV matches the notification target")
		return 2
	}
	if b.inScene {
		b.wantTV = b.sceneTV
	}
	kind := ""
	if tv != nil {
		kind = tv.Value("kind")
	}
	wantSp := planning.SpeakerWant(b.wantSp, s)
	spk, _, err := planning.SpeakerChoice(wantSp, tv, s)
	if err != nil {
		// A speaker that isn't there: the bash beam says so before any command (tvcommon
		// env), whatever the command and the TV
		var lookup config.LookupError
		if errors.As(err, &lookup) {
			fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), err.Error())
			b.logErr = lookup.ForLog() // nor the speakers
			return 2
		}
		return b.failed(err)
	}
	audioCommand := o == opVol || o == opMute || o == opUnmute
	standaloneSpeaker := false
	if !toolCmd && (o == opStatusJSON || audioCommand) {
		if speaker := planning.StandaloneSpeaker(snapshot, b.wantTV, wantSp, tv, spk); speaker != nil {
			spk = speaker
			standaloneSpeaker = true
		}
	}
	if !tvKinds[kind] { // a kind there isn't: said before any command, a scene's too
		fmt.Fprintf(b.stderr, "%s: TV '%s' has an unknown kind '%s' (lg, samsung, androidtv, chromecast, dlna or cec)\n", naming.Command(),
			tv.Value("name"), kind)
		return 1
	}
	if notifying && kind != "" && kind != "lg" {
		fmt.Fprintf(b.stderr, "%s: the %s (%s) can't show a message\n", naming.Command(), tv.Value("name"), kind)
		return 2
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
	if toolCmd && len(words) > 1 && kind == "samsung" && words[1] == "find" {
		b.exportSnapshot(snapshot.Environment, tv)
		// Samsung's wrapper called beam discover without forwarding arguments.
		if err := b.discover(false, s); err != nil {
			return b.failed(err)
		}
		return 0
	}
	// The Cast/DLNA tools historically use the caster's ordinary commands here,
	// including queue control. Other tools' tv cast always plays the arguments.
	if toolCmd && len(words) > 1 && words[1] == "cast" && (kind == "chromecast" || kind == "dlna") {
		b.exportSnapshot(snapshot.Environment, tv)
		if kind == "dlna" && os.Getenv("CAST_HOST") == "" && os.Getenv("BEAM_TV_HOST") == "" {
			return b.die(fmt.Sprintf("set the TV's host in %s (or run: rimokon setup)", config.ConfigFile()))
		}
		return b.casterWords(ctx, words[1:])
	}
	if casterCmd {
		b.exportSnapshot(snapshot.Environment, tv)
		return b.casterWords(ctx, words)
	}
	// beam youtube search, listed here, needs no TV; on the TV's screen, an LG TV's alone
	searchArgs, _ := splitAtDelimiter(rest)
	if o == opYoutubeSearch && (!slices.Contains(searchArgs, "--on-tv") || kind != "" && kind != "lg") {
		b.exportSnapshot(snapshot.Environment, tv)
		return b.searchAnywhere(ctx, rest, kind)
	}
	if screenCmd { // whatever the TV: the desktop's half is the same for them all
		b.exportSnapshot(snapshot.Environment, tv)
		return b.screenOn(ctx, words, tv)
	}
	// The speaker's commands need no TV of Go's kind, nor any TV: beam sonos, and vol, mute
	// and unmute with a speaker (one with an address: without, they're the TV's)
	spkCfg, hasSpeaker := speakerOf(spk)
	if audioCommand && spk != nil && !hasSpeaker && (standaloneSpeaker || strings.HasPrefix(wantSp, "=")) {
		name := spk.Value("name")
		b.logErr = "selected speaker has no address"
		return b.die(fmt.Sprintf("speaker '%s' has no address; set host in its [speaker.%s] table", name, name))
	}
	if speakerOperation(o, hasSpeaker) {
		b.exportSnapshot(snapshot.Environment, tv)
		if o == opSonos {
			return b.sonos(ctx, rest, spk)
		}
		c, ok := b.openSpeaker(spkCfg)
		if !ok {
			return b.speakerSetupError(spkCfg)
		}
		if o == opVol {
			return c.vol(ctx, rest)
		}
		return c.mute(ctx, o == opMute)
	}
	// The rest is the TV's, whatever speaker is linked (beam tv vol, and the pipe's and the
	// remote's volume keys), but for beam status, which has a line for the speaker too.
	// With no TV set up, LGTV_HOST or mDNS locates an LG TV.
	// beam devmode is an LG TV's, whatever the current TV: renew with no TV named renews
	// every LG TV's token, and the rest is said to be LG's alone (devmode)
	if o == opDevmode && kind != "" && kind != "lg" {
		b.exportSnapshot(snapshot.Environment, tv)
		return (&command{beam: b, tv: tv.Value("name"), kind: kind}).devmode(ctx, rest)
	}
	tk := kind
	if tk == "" {
		tk = "lg"
	}
	if toolCmd {
		o, rest = parseTool(tk, words[1:])
	}
	if len(words) == 0 {
		return b.help()
	}
	verb := words[0]
	if tvForm(words) { // beam tv alone isn't a command called tv: the tool's help, by kind
		verb = ""
		if len(words) > 1 {
			verb = words[1]
		}
	}
	toolVerb := toolCmd || reachesTool(o)
	if o == opNone && !toolCmd {
		if words[0] == "apps" {
			fmt.Fprintln(b.stderr, naming.Command()+": usage: rimokon apps --all [--json]   (or: rimokon apps [--json] [--refresh])")
			return 2
		}
		return b.die(fmt.Sprintf("unknown command or scene '%s' (rimokon --help, rimokon scenes)", words[0]))
	}
	b.exportSnapshot(snapshot.Environment, tv)
	cfg := device.Config{Kind: "lg"}
	if kind != "" {
		cfg = device.Config{Name: tv.Value("name"), Kind: kind, Host: tv.Value("host"), Fields: map[string]string{}}
		for _, k := range tv.Keys() {
			cfg.Fields[k] = tv.Value(k)
		}
	}
	drv, err := device.Open(cfg)
	if err != nil {
		return b.failed(err)
	}
	tvName := ""
	if tv != nil {
		tvName = tv.Value("name")
	}
	c := &command{beam: b, drv: drv, tv: tvName, kind: kind, spk: spk}
	if o == opTestScreen {
		return c.testScreen(ctx, rest, tv)
	}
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
			fmt.Fprintf(c.stderr, "%s: set the TV's host in %s (or run: rimokon setup)\n", naming.Command(), config.ConfigFile())
			return 1
		}
		if !v.wraps[verb] {
			fmt.Fprintf(c.stderr, naming.Command()+": "+v.wrapper+"\n", c.tv, verb)
			return 1
		}
	}
	if o == opDevmode && len(rest) > 0 && rest[0] == "install" {
		// Cancel the install on a signal, but keep its bounded reconnect and
		// staging cleanup alive until they finish, even after another signal.
		return c.stoppablyThen(ctx, func(func()) {}, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
	}
	if !stoppable[c.kind] {
		return c.signalled(ctx, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
	}
	return c.stoppably(ctx, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
}

// receivedSignal lets tests observe the moment signalled takes a signal, before its
// choice of catcher. In a normal run it does nothing.
var receivedSignal = func() {}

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
		// A subprocess can end on the terminal's signal before our signal reader
		// receives it. Stop waits for delivery, so a caught signal still counts.
		signal.Stop(ch)
		if c.endBy == 0 {
			select {
			case sig := <-ch:
				return c.stoppedBy(sig.(syscall.Signal))
			default:
			}
		}
		return code
	case sig := <-ch:
		receivedSignal()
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
		return c.statusJSON(ctx, tv, slices.Contains(rest, "--target"))
	case opToolStatus:
		if _, ok := c.tvStatus(ctx, c.stdout, c.stderr); !ok {
			return 1
		}
		return 0
	case opToolHelp:
		h := c.voice().help
		if h == "" {
			return c.cantDo("show its tool's help")
		}
		fmt.Fprintln(c.stdout, h)
		return 0
	case opToolCommand: // rest: the tool's command first
		t, ok := c.drv.(device.ToolCommander)
		if !ok {
			return c.cantDo("run its tool's command")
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
		return c.pipe(ctx, rest)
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
	return c.die("unknown TV command (rimokon tv --help)")
}

// export sets what the bash beam exports to the programs it runs: every setting in the
// learned file and then the config (set -a), the speaker picked, and the TV picked.
func (b *beam) export(tv *config.Dict) error {
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		return err
	}
	b.exportSnapshot(snapshot.Environment, tv)
	return nil
}

func (b *beam) exportSnapshot(environment *config.Dict, tv *config.Dict) {
	for _, key := range environment.Keys() {
		if key == "BEAM_NO_DISCOVERY" && os.Getenv(key) != "" && os.Getenv(key) != "0" {
			continue
		}
		os.Setenv(key, environment.Value(key))
	}
	b.exportSelection(tv)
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
