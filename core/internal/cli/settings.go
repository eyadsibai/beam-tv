package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/sleeptimer"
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
	"library": true, "web": true,
	"doctor": true, "videos": true}

// isOwn says whether the words are one of ownCommands, or set or cancel a sleep timer, or are
// beam apps but --all (the TV's own list, apps.go).
func isOwn(words []string) bool {
	_, sleep := sleepArgs(words)
	return sleep || isFavourites(words) || len(words) > 0 && ownCommands[words[0]]
}

// own does one of isOwn's commands; done is false when the words are another command's.
func (b *beam) own(words []string) (code int, done bool) {
	if len(words) > 1 && isOwn(words[1:]) && !isBashCommand(words[0]) && !isScene(words[0]) {
		if s, err := config.Settings(); err == nil { // beam <tv> <command>
			if name, ok := config.TVNamed(words[0], s); ok {
				b.wantTV, words = name, words[1:]
			}
		}
	}
	if !isOwn(words) {
		return 0, false
	}
	b.words, b.logAs = words, "beam"
	cmd, args := words[0], words[1:]
	if a, ok := sleepArgs(words); ok {
		cmd, args = "sleep", a
	}
	switch cmd { // before the config, which may be what's wrong
	case "log":
		b.logAs = "-"
		return b.log(args), true
	case "logs":
		b.logAs = "-"
		return b.logs(args), true
	case "doctor":
		return b.doctor(context.Background(), args), true
	case "library":
		return b.library(args), true
	case "tvs", "speakers", "discover":
		if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
			fmt.Fprintf(b.stderr, "beam: usage: beam %s [--json]\n", cmd)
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
			return b.die("usage: beam firewall [remove]"), true
		}
	case "use":
		if len(args) != 1 {
			return b.die("usage: beam use <tv>   (see: beam tvs)"), true
		}
	case "forget":
		if len(args) != 1 {
			return b.die("usage: beam forget <tv>"), true
		}
	}
	if err := b.settingsReady(); err != nil {
		return b.failed(err), true
	}
	if err := b.settingsCommand(cmd, args); err != nil {
		var quit exitCode
		if errors.As(err, &quit) {
			return int(quit), true
		}
		return b.failed(err), true
	}
	return 0, true
}

// readSettings says what's wrong with the settings: a file that can't be read, or a line that
// isn't a plain value (config.Plain).
func (b *beam) readSettings() error {
	if err := config.Readable(); err != nil {
		return err
	}
	return config.Plain()
}

// settingsReady is what every command does before it reads the settings: they can be read
// and are plain values, the layout from before Beam is moved over (saying so), and what was
// moved is plain too. Its error is for failed, which says it.
func (b *beam) settingsReady() error {
	if err := b.readSettings(); err != nil {
		return err
	}
	if err := config.Migrate(b.stderr); err != nil {
		return err
	}
	return config.Plain()
}

// complete is beam --complete tvs|speakers, for the shells' completions: the same lists, from the
// settings' text alone. A press of Tab never runs a config that only a shell reads, moves
// settings or logs a line.
func (b *beam) complete(what string) int {
	b.logAs = "-"
	// A file it can't read: nothing to offer, and nothing said (a list from half of them
	// would mislead). A config that isn't plain values is listed all the same, from its text
	if config.Readable() != nil {
		return 1
	}
	s, err := config.Settings()
	if err != nil {
		return 1
	}
	os.Setenv("BEAM_TV", cmp.Or(b.wantTV, s.Value("BEAM_TV")))
	switch what {
	case "tvs":
		err = config.ListTVs(false, b.stdout)
	case "speakers":
		err = config.ListSpeakers(false, b.stdout)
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
var errNoTV = errors.New("no TV set up yet; run: beam setup")

func (b *beam) settingsCommand(cmd string, args []string) error {
	s, err := config.Settings()
	if err != nil {
		return err
	}
	switch cmd {
	case "tvs", "speakers": // they need no current TV: one that's gone marks none
		os.Setenv("BEAM_TV", cmp.Or(b.wantTV, s.Value("BEAM_TV")))
		if cmd == "tvs" {
			return config.ListTVs(len(args) == 1, b.stdout)
		}
		return config.ListSpeakers(len(args) == 1, b.stdout)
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
	case "setup", "firewall", "wait-tv", "sleep", "web", "apps", "videos": // export the settings for their programs and drivers
		if err := b.export(tv); err != nil {
			return err
		}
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
				fmt.Fprintf(b.stderr, "beam: its sleep timer is still there: %s\n", err)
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
		return exit(b.favourites(context.Background(), tv, args))
	case "videos":
		return exit(b.videos())
	case "web":
		return exit(b.web(context.Background(), name, args))
	case "wait-tv":
		return exit(b.waitTV(context.Background(), name, args))
	case "discover":
		if s.Has("DLNA_PORT") { // the config's counts over the environment's, as in bash
			os.Setenv("DLNA_PORT", s.Value("DLNA_PORT"))
		}
		return b.discover(len(args) == 1, s)
	}
	if len(args) != 1 {
		return errors.New("usage: beam link <speaker|none>   (see: beam speakers)")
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
// the config is exit 2, as tvcommon's LookupError and ValueError; anything else is 1.
func (b *beam) failed(err error) int {
	var code stopped
	if errors.As(err, &code) {
		return int(code)
	}
	var notPlain config.NotPlain
	if errors.As(err, &notPlain) { // (what it says of the line, the log has none of)
		fmt.Fprintf(b.stderr, "beam: %s\n", err)
		b.logErr = notPlain.ForLog()
		return 2
	}
	fmt.Fprintf(b.stderr, "beam: %s\n", strings.Trim(config.Describe(err), "'"))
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
