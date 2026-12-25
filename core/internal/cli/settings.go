package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/library"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/sleeptimer"
)

// beam's own commands that read or change its settings and its log, not a TV: tvs, speakers,
// use, link and forget here, discover in discover.go, log and logs in logs.go, library in
// library.go, doctor in doctor.go; and the lists the remotes ask for, apps (the favourites) in
// favourites.go and videos in videos.go. They print what the bash beam and tvcommon.py printed,
// and leave the same files, but for what docs/go-redesign.md lists ("The settings and the log");
// core/internal/contract/settings and logs
// hold both to it. Their log lines are beam's, as they always were.

// ownCommands are the commands own does.
var ownCommands = map[string]bool{"tvs": true, "speakers": true, "use": true, "link": true, "forget": true,
	"discover": true, "setup": true, "firewall": true, "wait-tv": true, "log": true, "logs": true,
	"library": true, "shows": true, "web": true,
	"doctor": true, "videos": true, "settings": true}

// isOwn says whether the words are one of ownCommands, or set or cancel a sleep timer, or are
// beam apps but --all (the TV's own list, apps.go).
func isOwn(words []string) bool {
	_, sleep := sleepArgs(words)
	return sleep || isFavourites(words) || len(words) > 0 && ownCommands[words[0]]
}

// own does one of isOwn's commands; done is false when the words are another command's.
func (b *beam) own(words []string) (code int, done bool) {
	var snapshot *config.DispatchSettings
	if len(words) > 1 && isOwn(words[1:]) && !isCommand(words[0]) && !isScene(words[0]) {
		if s, err := config.ReadDispatchSettings(); err == nil { // beam <tv> <command>
			if name, ok := config.TVNamed(words[0], s.Values); ok {
				b.wantTV, words = name, words[1:]
				snapshot = &s
			}
		}
	}
	if !isOwn(words) {
		return 0, false
	}
	b.words, b.logAs = words, "beam"
	if code, done := b.commandHelp(words); done {
		return code, true
	}
	cmd, args := words[0], words[1:]
	if a, ok := sleepArgs(words); ok {
		cmd, args = "sleep", a
	}
	switch cmd { // before the config, which may be what's wrong
	case "settings":
		b.logAs = "-"
		if len(args) > 0 && args[0] == "move" {
			return b.settingsMove(args[1:]), true
		}
		return b.settingsMigration(args), true
	case "log":
		b.logAs = "-"
		return b.log(args), true
	case "logs":
		b.logAs = "-"
		return b.logs(args), true
	case "doctor":
		return b.doctor(context.Background(), args), true
	case "shows":
		return b.shows(args), true
	case "library":
		return b.library(args), true
	case "tvs", "speakers", "discover":
		if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
			fmt.Fprintf(b.stderr, "%s: usage: rimokon %s [--json]\n", naming.Command(), cmd)
			return 2, true
		}
	case "setup":
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
			fmt.Fprint(b.stdout, setupHelp)
			return 0, true
		}
	case "web":
		if code, done := b.webFirst(args); done {
			return code, true
		}
	case "firewall":
		if len(args) > 0 && args[0] != "add" && args[0] != "remove" {
			return b.die("usage: rimokon firewall [remove]"), true
		}
	case "use":
		if len(args) != 1 {
			return b.die("usage: rimokon use <tv>   (see: rimokon tvs)"), true
		}
	case "forget":
		if len(args) != 1 {
			return b.die("usage: rimokon forget <tv>"), true
		}
	}
	if snapshot == nil {
		s, err := config.ReadDispatchSettings()
		if err != nil {
			return b.failed(err), true
		}
		snapshot = &s
	}
	if err := b.settingsCommand(cmd, args, *snapshot); err != nil {
		var quit exitCode
		if errors.As(err, &quit) {
			return int(quit), true
		}
		return b.failed(err), true
	}
	return 0, true
}

const settingsMoveUsage = "rimokon settings move\nGive the settings, state and cache folders their new name, rimokon. The old name stays as a link. A folder your dotfiles manage is left alone.\n"

// settingsMove is beam settings move (config.MoveFolders).
func (b *beam) settingsMove(args []string) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(b.stdout, settingsMoveUsage)
		return 0
	}
	if len(args) > 0 {
		fmt.Fprint(b.stderr, settingsMoveUsage)
		return 2
	}
	const nothing = "nothing to move: no folder has the old name"
	if !config.FoldersToMove() { // looked at first: nothing is made for a move that isn't
		fmt.Fprintln(b.stdout, nothing)
		return 0
	}
	resume, err := caster.Pause()
	switch {
	case errors.Is(err, caster.ErrPlaying):
		return b.die(err.Error() + ", and the cast service uses these folders: end it first (rimokon cast quit), then run this again")
	case errors.Is(err, caster.ErrServiceStays):
		return b.die(err.Error() + ", and it uses these folders: finish the check, or run rimokon cast quit, then run this again")
	case err != nil:
		return b.failed(err)
	}
	defer resume()
	if !config.FoldersToMove() { // another move was at it meanwhile
		fmt.Fprintln(b.stdout, nothing)
		return 0
	}
	left, err := config.MoveFolders(b.stdout)
	if err != nil {
		return b.failed(err)
	}
	for _, why := range left {
		fmt.Fprintln(b.stderr, naming.Command()+": "+why.Error())
	}
	if len(left) > 0 {
		return 1
	}
	return 0
}

func (b *beam) settingsMigration(args []string) int {
	const usage = settingsMoveUsage + "rimokon settings migrate [--print]\nConvert the former plain config to config.toml once. --print writes only the conversion to stdout. The converter will be removed in a later release.\n"
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || len(args) == 2 && args[0] == "migrate" && (args[1] == "--help" || args[1] == "-h") {
		fmt.Fprint(b.stdout, usage)
		return 0
	}
	if args[0] != "migrate" || len(args) > 2 || len(args) == 2 && args[1] != "--print" {
		fmt.Fprint(b.stderr, usage)
		return 2
	}
	if err := config.MigrateLegacy(len(args) == 2, b.stdout, b.stderr); err != nil {
		return b.failed(err)
	}
	return 0
}

// complete is beam --complete tvs|speakers, for the shells' completions: the same lists, from the
// settings' text alone. A press of Tab never runs a config that only a shell reads, moves
// settings or logs a line.
func (b *beam) complete(what string) int {
	b.logAs = "-"
	if what == "help" {
		for _, topic := range helpTopics() {
			fmt.Fprintln(b.stdout, topic)
		}
		return 0
	}
	// A file it can't read: nothing to offer (a list from half of them
	// would mislead). An old config gets the explicit migration instructions.
	s, err := config.Settings()
	if err != nil {
		var legacy config.LegacyConfig
		if errors.As(err, &legacy) {
			return b.failed(err)
		}
		return 1
	}
	os.Setenv("BEAM_TV", cmp.Or(b.wantTV, s.Value("BEAM_TV")))
	switch what {
	case "tvs":
		err = config.ListTVsFrom(s, false, b.stdout)
	case "speakers":
		err = config.ListSpeakersFrom(s, false, b.stdout)
	case "libraries":
		for _, l := range library.AllFrom(s) {
			fmt.Fprintln(b.stdout, l.Name)
		}
	default:
		return 2
	}
	if err != nil {
		return 1
	}
	return 0
}

// exit is a command's exit code as an error: what it has to say, it has said.
func exit(code int) error {
	if code == 0 {
		return nil
	}
	return exitCode(code)
}

// errNoTV is beam link's with no TV to link.
var errNoTV = errors.New("no TV set up yet; run: rimokon setup")

func (b *beam) settingsCommand(cmd string, args []string, snapshot config.DispatchSettings) error {
	s := snapshot.Values
	b.settings = s
	switch cmd {
	case "web":
		// A guest link has a TV of its own, so no current one is needed, nor one that's still there
		if o, _ := parseWeb(args); o.guest.do != "" {
			b.exportSnapshot(snapshot.Environment, config.NewDict())
			return exit(b.web(context.Background(), "", args))
		}
	case "tvs", "speakers": // they need no current TV: one that's gone marks none
		if len(args) == 0 {
			if names, _ := config.TVs(s); cmd == "tvs" && len(names) == 0 {
				fmt.Fprintln(b.stderr, naming.Command()+": no TV is set up yet; run: rimokon setup")
				return nil
			}
			if names, _ := config.Speakers(s); cmd == "speakers" && len(names) == 0 {
				fmt.Fprintln(b.stderr, naming.Command()+": no speaker is set up yet; run: rimokon setup")
				return nil
			}
		}
		os.Setenv("BEAM_TV", cmp.Or(b.wantTV, s.Value("BEAM_TV")))
		if cmd == "tvs" {
			return config.ListTVsFrom(s, len(args) == 1, b.stdout)
		}
		return config.ListSpeakersFrom(s, len(args) == 1, b.stdout)
	}
	tv, err := config.ResolveTV(b.wantTV, s)
	if tv == nil || err != nil {
		tv = config.NewDict()
	}
	name := tv.Value("name") // for the log's line
	if err != nil && (cmd == "link" || cmd == "discover") {
		name = cmp.Or(s.Value("BEAM_TV"), os.Getenv("BEAM_TV")) // it stops here: the one that's gone
	}
	os.Setenv("BEAM_TV", name)
	os.Setenv("BEAM_TV_KIND", tv.Value("kind"))
	switch cmd {
	case "setup", "firewall", "wait-tv", "sleep", "web", "apps", "videos", "discover": // export the settings for their programs and drivers
		b.exportSnapshot(snapshot.Environment, tv)
	}
	switch cmd {
	case "setup":
		return exit(b.setup(context.Background(), args))
	case "use": // nor do these two: they're how a current TV that's gone is put right
		name, err := config.UseTV(args[0])
		if err == nil {
			fmt.Fprintf(b.stdout, "commands now go to %s\n", name)
		}
		return err
	case "forget":
		name, err := config.ForgetTV(args[0])
		if err == nil {
			fmt.Fprintf(b.stdout, "forgot %s\n", name)
			// Its timer isn't for another TV that's given the name
			if _, err := sleeptimer.Cancel(context.Background(), name); err != nil {
				fmt.Fprintf(b.stderr, "%s: its sleep timer is still there: %s\n", naming.Command(), err)
			}
		}
		return err
	}
	if err != nil {
		return err
	}
	want := cmp.Or(b.wantSp, s.Value("BEAM_SPEAKER"), s.Value("BEAM_SONOS"))
	if _, err := config.ResolveSpeaker(want, tv, s, false); err != nil {
		return err
	}
	switch cmd {
	case "firewall":
		action := "add"
		if len(args) > 0 {
			action = args[0]
		}
		return exit(b.firewall(context.Background(), name, action))
	case "sleep":
		return exit(b.sleepOf(context.Background(), tv, args))
	case "apps":
		return exit(b.favourites(b.nobodyTyped(context.Background(), append([]string{"apps"}, args...)), tv, args))
	case "videos":
		return exit(b.videos())
	case "web":
		return exit(b.web(context.Background(), name, args))
	case "wait-tv":
		return exit(b.waitTV(context.Background(), name, args))
	case "discover":
		return b.discover(len(args) == 1, s)
	}
	if len(args) != 1 {
		return errors.New("usage: rimokon link <speaker|none>   (see: rimokon speakers)")
	}
	if tv.Value("name") == "" {
		return errNoTV
	}
	speaker := args[0]
	if speaker == "none" || speaker == "-" {
		speaker = ""
	}
	return config.LinkSpeaker(tv.Value("name"), speaker)
}

// failed says why a change or a list couldn't be made. What's wrong with the word given or
// the config is exit 2, as tvcommon's LookupError and ValueError. Migration-required
// is a permanent configuration error, and other failures are 1.
func (b *beam) failed(err error) int {
	var code stopped
	if errors.As(err, &code) {
		return int(code)
	}
	var legacy config.LegacyConfig
	if errors.As(err, &legacy) {
		fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), err)
		b.logErr = "settings migration required"
		return config.LegacyConfigExit
	}
	var notPlain config.NotPlain
	if errors.As(err, &notPlain) { // (what it says of the line, the log has none of)
		fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), err)
		b.logErr = notPlain.ForLog()
		return 2
	}
	fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), strings.Trim(config.Describe(err), "'"))
	var lookup config.LookupError
	var readOnly config.ReadOnlyConfig
	var notText config.NotUTF8
	var unsafe config.Unsafe
	if errors.As(err, &unsafe) { // it may name a TV
		b.logErr = unsafe.Path + " isn't changed: " + unsafe.ForLog()
	}
	var unremovable config.Unremovable
	if errors.As(err, &unremovable) { // it names a key path
		b.logErr = unremovable.ForLog()
	}
	if errors.As(err, &lookup) { // it names those there are
		b.logErr = lookup.ForLog()
	}
	if errors.As(err, &lookup) || errors.As(err, &readOnly) || errors.As(err, &notText) ||
		errors.As(err, &unsafe) {
		return 2
	}
	return 1
}
