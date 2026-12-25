package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/planning"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// line is a command told apart by its words alone, without the settings. rimokon explain goes by
// it too, so that it says what the command would do.
type line struct {
	words  []string
	op     op // opNone when it's none of the TV's or the speaker's (or beam tv <command>)
	rest   []string
	tool   bool // beam tv <command>, but on and off (beam's own, for every kind): parseTool's, by kind
	screen bool // beam screen or headless
	caster bool // beam cast, seek or gui
	audio  bool // vol, mute or unmute: the speaker's, when there's one
	// beam <scene>, or a word that's neither a command nor a scene: said once the TV and the
	// speaker are worked out, as the bash beam does. (beam youtube alone, with a scene called
	// youtube, runs it)
	scene     bool
	notifying bool // beam notify
	private   bool // beam notify --stdin
}

// searchesHere: beam youtube search, listed here, needs no TV. On the TV's screen (--on-tv), it's
// an LG TV's alone.
func (l line) searchesHere(kind string) bool {
	if l.op != opYoutubeSearch {
		return false
	}
	options, _ := splitAtDelimiter(l.rest)
	return !slices.Contains(options, "--on-tv") || !device.About(cmp.Or(kind, config.DefaultKind)).YouTubeSearch
}

func classify(words []string) line {
	l := line{words: words}
	l.op, l.rest = parse(words)
	l.tool = tvForm(words) && !tvOnOff(words)
	l.screen = screenForm(words)
	l.caster = len(words) > 0 && (words[0] == "cast" || words[0] == "seek" || words[0] == "gui")
	l.audio = l.op == opVol || l.op == opMute || l.op == opUnmute
	l.scene = l.op == opNone && !l.tool && !l.screen && len(words) > 0 &&
		(!isCommand(words[0]) || words[0] == "youtube" && len(words) == 1)
	args, notifying := notifyForm(words)
	l.notifying = notifying
	l.private = notifying && notificationFromStdin(args)
	return l
}

// verb is the TV's command: beam tv <verb>, or the first word ("" for beam tv alone, its tool's help).
func (l line) verb() string {
	if !tvForm(l.words) {
		return l.words[0]
	}
	if len(l.words) > 1 {
		return l.words[1]
	}
	return ""
}

// speakerChoice is the speaker a command goes by, and why it's that one.
type speakerChoice struct {
	want       string       // what was asked for: an option, or else the settings or the environment
	picked     *config.Dict // nil: none
	why        string
	standalone bool // nobody asked, and there's no TV: the first speaker there is
}

// speakerFor picks the speaker for l and tv (nil: no TV), the same for the command and for
// rimokon explain.
func (b *beam) speakerFor(l line, snapshot config.DispatchSettings, tv *config.Dict) (c speakerChoice, err error) {
	c.want = planning.SpeakerWant(b.wantSp, snapshot.Values)
	if c.picked, c.why, err = planning.SpeakerChoice(c.want, tv, snapshot.Values); err != nil {
		return c, err
	}
	if l.op == opReceiver && c.picked == nil && c.want == "" {
		names, all := config.Speakers(snapshot.Values)
		if len(names) == 1 {
			c.picked, c.why = all[names[0]], "only_speaker"
		}
	}
	if !l.tool && (l.op == opStatusJSON || l.op == opStatus || l.audio) {
		if first := planning.StandaloneSpeaker(snapshot, b.wantTV, c.want, tv, c.picked); first != nil && (l.op != opStatus || device.AboutSpeaker(first.Value("kind")).NativeDB) {
			c.picked, c.why, c.standalone = first, "first_speaker", true
		}
	}
	return c, nil
}

// noAddress is whether l is for a speaker that has none. (One that's only linked to the TV
// leaves the command to the TV.)
func (c speakerChoice) noAddress(l line) bool {
	_, has := speakerOf(c.picked)
	return l.audio && c.picked != nil && !has && (c.standalone || strings.HasPrefix(c.want, "="))
}

// request is a command line with what the settings say it's for: all carryOut goes by.
type request struct {
	line
	snapshot config.DispatchSettings
	tv       *config.Dict // nil: none is set up
	kind     string       // "": no TV, or one with neither kind nor address
	speaker  speakerChoice
}

// settle reads the settings, once, and finds the TV and the speaker the command is for: nil and
// the exit code when it has been answered on the way, or refused.
func (b *beam) settle(ctx context.Context, words []string) (*request, int) {
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		return nil, b.unreadable(ctx, words, err)
	}
	s := snapshot.Values
	b.settings = s
	// The presentation owns an exact target and reads the address only from
	// the saved record. Prefix matching and an environment default must not change it.
	if len(words) > 0 && words[0] == "present" {
		b.words = words
		return nil, b.present(ctx, words[1:], s)
	}
	words = b.takeTVsName(words, s)
	if code, done := b.withoutTV(ctx, words); done {
		return nil, code
	}
	if inventoryForm(words) {
		return nil, b.inventory(ctx, words, snapshot.Environment)
	}
	r := &request{line: classify(words), snapshot: snapshot}
	if r.private && !b.namesTVExactly(s) {
		fmt.Fprintln(b.stderr, naming.Command()+": "+errPrivateTV.Error())
		return nil, 2
	}
	r.tv, err = config.ResolveTV(b.wantTV, s)
	if err == nil && r.tv != nil {
		r.kind = r.tv.Value("kind")
	}
	if tvHelpRequested(words) {
		fmt.Fprintln(b.stdout, strings.TrimSuffix(tvHelpForKind(r.kind), "\n"))
		return nil, 0
	}
	if casterHelpRequested(words) {
		if err == nil {
			b.exportSnapshot(snapshot.Environment, r.tv)
		}
		return nil, b.casterWords(ctx, words)
	}
	if err != nil {
		// A TV that isn't there (a LookupError, its only error): the bash beam says so before
		// any command (tvcommon env), a scene's too, and before a speaker that isn't there
		return nil, b.notThere(err)
	}
	if r.private && r.tv == nil && b.wantTV != "" {
		fmt.Fprintln(b.stderr, naming.Command()+": no configured TV matches the notification target")
		return nil, 2
	}
	if b.inScene {
		b.wantTV = b.sceneTV
	}
	if r.speaker, err = b.speakerFor(r.line, snapshot, r.tv); err != nil {
		// A speaker that isn't there: the bash beam says so before any command (tvcommon
		// env), whatever the command and the TV
		return nil, b.notThere(err)
	}
	if !knownKind(r.kind) { // a kind there isn't: said before any command, a scene's too
		fmt.Fprintf(b.stderr, "%s: TV '%s' has an unknown kind '%s' (%s)\n", naming.Command(),
			r.tv.Value("name"), r.kind, config.OneOf(config.OwnKinds))
		return nil, 1
	}
	if r.notifying && r.kind != "" && !device.About(r.kind).Messages {
		fmt.Fprintf(b.stderr, "%s: the %s (%s) can't show a message\n", naming.Command(), r.tv.Value("name"), r.kind)
		return nil, 2
	}
	return r, 0
}

// takeTVsName is the command after a TV's name (or a unique prefix of one), when it begins with
// one: beam <tv> <command>. A command or a scene of that name comes first.
func (b *beam) takeTVsName(words []string, s *config.Dict) []string {
	if len(words) > 1 && !isCommand(words[0]) && !isScene(words[0]) {
		if name, ok := config.TVNamed(words[0], s); ok {
			b.explicitTV, b.explicitTVSet = words[0], true
			b.wantTV, words = name, words[1:]
		}
	}
	b.words = words
	return helpWords(words)
}

// withoutTV answers what needs no TV, nor one that's there, now that a TV's name before it is
// known to be one.
func (b *beam) withoutTV(ctx context.Context, words []string) (code int, done bool) {
	if code, done := b.commandHelp(words); done {
		return code, true
	}
	if len(words) > 1 && !isCommand(words[0]) && helpFlag(words[1:]) != "" {
		if isScene(words[0]) {
			return b.sceneHelp(), true
		}
		return b.noSuchHelp(words[0]), true
	}
	switch {
	case len(words) > 0 && words[0] == "scenes":
		return b.listScenes(), true
	case adaptersForm(words): // beam desk adapters: the computer's, whatever the TV
		return b.adapters(ctx, words[1:]), true
	case len(words) > 0 && words[0] == "mpris": // beam living mpris: the media keys, for that TV
		return b.mpris(words[1:]), true
	}
	return 0, false
}

// unreadable says what's wrong with the settings, but for help, which doesn't need them.
func (b *beam) unreadable(ctx context.Context, words []string, err error) int {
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

// errPrivateTV: a private message mustn't end up on another TV.
var errPrivateTV = errors.New("notify --stdin needs an explicit, exact TV name (-t NAME)")

// namesTVExactly is whether the command line itself has a TV's whole name.
func (b *beam) namesTVExactly(s *config.Dict) bool {
	_, tvs := config.TVs(s)
	name := strings.TrimPrefix(b.explicitTV, "=")
	return name != "" && tvs[name] != nil
}

// notThere says which TV or speaker isn't there. The log's line doesn't list those there are.
func (b *beam) notThere(err error) int {
	var lookup config.LookupError
	if !errors.As(err, &lookup) {
		return b.failed(err)
	}
	fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), err)
	b.logErr = lookup.ForLog()
	return 2
}
