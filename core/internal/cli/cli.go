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
