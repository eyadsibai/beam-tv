package cli

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// nobodyTyped is ctx for these words: pair.ByItself when rimokon web and the like run them, and for the
// JSON that the bar and the apps read, again and again.
func (b *beam) nobodyTyped(ctx context.Context, words []string) context.Context {
	if len(words) > 0 && words[0] == "tv" {
		words = words[1:]
	}
	read := len(words) > 0 && (words[0] == "status" || words[0] == "apps") && slices.Contains(words, "--json")
	if read {
		ctx = pair.OverAgain(ctx)
	}
	if b.byItself = b.byItself || read || pair.RunByItself(); b.byItself {
		return pair.ByItself(ctx)
	}
	return ctx
}

// carryOut does what the command line asks, for the TV and the speaker settled on. When rimokon web
// runs it for a press of a key, it isn't done late: it ends once it's too late, and says so last.
func (b *beam) carryOut(ctx context.Context, r *request) int {
	ctx = b.nobodyTyped(ctx, r.words)
	made, times, pressed := keypress.OfCommand()
	if !pressed {
		return b.carry(ctx, r)
	}
	b.times = times
	presses := keypress.New(func(string) {})
	defer presses.End()
	p := presses.Behind("key", made) // it has to connect first
	defer p.Done()
	ctx, done := keypress.Until(p.In(netdial.Limited(ctx, keypress.Wait)))
	defer done()
	code := b.carry(ctx, r)
	if code != 0 && p.Late() && b.endBy == 0 {
		fmt.Fprintf(b.stderr, "%s: %v\n", naming.Command(), keypress.ErrLate)
		return 1
	}
	return code
}

func (b *beam) carry(ctx context.Context, r *request) int {
	words, kind := r.words, r.kind
	if len(words) > 0 && words[0] == "message" {
		return b.messagePicture(ctx, words[1:], r)
	}
	switch ownCommand(words) { // for any TV, once the settings are read
	case "help":
		b.logAs = "beam"
		return b.help()
	case "menu":
		b.logAs = "beam"
		return b.menu(words[1:])
	}
	if words[0] == "activity" {
		return b.activity(ctx, r)
	}
	if r.scene {
		return b.sceneOrUnknown(ctx, words[0], r.tv)
	}
	if r.tool && r.verb() == "find" && voiceOf(kind).discovers {
		b.exportFor(r)
		// Samsung's wrapper called beam discover without forwarding arguments.
		if err := b.discover(false, r.snapshot.Values); err != nil {
			return b.failed(err)
		}
		return 0
	}
	// The Cast/DLNA tools historically use the caster's ordinary commands here,
	// including queue control. Other tools' tv cast always plays the arguments.
	if r.tool && r.verb() == "cast" && voiceOf(kind).casts {
		b.exportFor(r)
		if voiceOf(kind).castsToHost && config.OtherAddress(kind) == "" && os.Getenv("BEAM_TV_HOST") == "" {
			return b.die(fmt.Sprintf("set the TV's host in %s (or run: rimokon setup)", config.ConfigFile()))
		}
		return b.casterWords(ctx, words[1:])
	}
	if r.caster {
		b.exportFor(r)
		return b.casterWords(ctx, words)
	}
	if r.searchesHere(kind) {
		b.exportFor(r)
		return b.searchAnywhere(ctx, r.rest, kind)
	}
	if r.screen { // whatever the TV: the desktop's half is the same for them all
		b.exportFor(r)
		return b.screenOn(ctx, words, r.tv)
	}
	// The speaker's commands need no TV of Go's kind, nor any TV: beam sonos, and vol, mute
	// and unmute with a speaker (one with an address: without, they're the TV's)
	if r.op == opReceiver {
		b.exportFor(r)
		return b.receiverCommand(ctx, r.rest, r.speaker.picked)
	}
	if r.speaker.noAddress(r.line) {
		name := r.speaker.picked.Value("name")
		b.logErr = "selected speaker has no address"
		return b.die(fmt.Sprintf("speaker '%s' has no address; set host in its [speaker.%s] table", name, name))
	}
	if cfg, has := speakerOf(r.speaker.picked); speakerOperation(r.op, has) {
		b.exportFor(r)
		return b.onSpeaker(ctx, r, cfg)
	}
	return b.onTV(ctx, r)
}

// onSpeaker does the speaker's command, at cfg.
func (b *beam) onSpeaker(ctx context.Context, r *request, cfg device.SpeakerConfig) int {
	if r.op == opSonos {
		return b.sonos(ctx, r.rest, r.speaker.picked)
	}
	c, ok := b.openSpeaker(cfg)
	if !ok {
		return b.speakerSetupError(cfg)
	}
	if r.op == opVol {
		return c.vol(ctx, r.rest)
	}
	return c.mute(ctx, r.op == opMute)
}

// onTV does the TV's command, whatever speaker is linked (beam tv vol, and the pipe's and the
// remote's volume keys), but for beam status, which has a line for the speaker too. With no TV
// set up, LGTV_HOST or mDNS locates an LG TV.
func (b *beam) onTV(ctx context.Context, r *request) int {
	words, o, rest, kind := r.words, r.op, r.rest, r.kind
	// beam devmode is an LG TV's, whatever the current TV: renew with no TV named renews
	// every LG TV's token, and the rest is said to be LG's alone (devmode)
	if o == opDevmode && kind != "" && !device.About(kind).DevMode {
		b.exportFor(r)
		return (&command{beam: b, tv: r.tv.Value("name"), kind: kind}).devmode(ctx, rest)
	}
	if r.tool {
		o, rest = parseTool(cmp.Or(kind, config.DefaultKind), words[1:])
	}
	if o == opNone && !r.tool {
		if words[0] == "apps" {
			fmt.Fprintln(b.stderr, naming.Command()+": usage: rimokon apps --all [--json]   (or: rimokon apps [--json] [--refresh])")
			return 2
		}
		return b.die(fmt.Sprintf("unknown command or scene '%s' (rimokon --help, rimokon scenes)", words[0]))
	}
	b.exportFor(r)
	cfg, name := device.Config{Kind: config.DefaultKind}, ""
	if r.tv != nil {
		name = r.tv.Value("name")
	}
	if kind != "" {
		cfg = tvConfig(name, r.tv)
	}
	drv, err := device.Open(cfg)
	if err != nil {
		return b.failed(err)
	}
	c := &command{beam: b, drv: drv, tv: name, kind: kind, spk: r.speaker.picked}
	if o == opTestScreen {
		return c.testScreen(ctx, rest, r.tv)
	}
	return c.dispatch(ctx, o, rest, r.tv, r.verb(), r.tool || reachesTool(o))
}

// dispatch runs the command o for the TV c has open, once nothing about its kind refuses it:
// where it runs (device.Supporter: HDMI-CEC needs Linux), then, when the command is the TV's
// tool's (toolVerb), what that tool refused by its name (verb) alone, whatever its arguments
// ("can't open apps", "unknown command 'dance'"), then what the bash beam's function for the
// kind (voice.wrapper) didn't pass on.
func (c *command) dispatch(ctx context.Context, o op, rest []string, tv *config.Dict, verb string, toolVerb bool) int {
	if o == opOn && tv != nil && device.About(tv.Value("kind")).WakeOnLAN && remoteTV(tv) {
		if alias := tv.Value("wake_relay"); alias != "" && tv.Value("remote") == "1" {
			if err := route.Wake(ctx, alias, tv.Value("name")); err != nil {
				return c.say(err)
			}
			fmt.Fprintln(c.stdout, "wake requested through the home relay")
			return 0
		}
		if !device.About(tv.Value("kind")).DirectedWake {
			return c.say(route.ErrWake)
		}
	}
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
	if (o == opDevmode || o == opTVDevmode) && len(rest) > 0 && rest[0] == "install" {
		// Cancel the install on a signal, but keep its bounded reconnect and
		// staging cleanup alive until they finish, even after another signal.
		return c.stoppablyThen(ctx, func(func()) {}, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
	}
	// Its adapter has to be let go: cec-client would keep it if Rimokon ended without stopping it (it
	// runs in a session of its own, where the terminal's Ctrl-C doesn't reach it). So these run until a
	// signal that ends Rimokon (untilSignal), and the session is closed.
	if !device.About(c.kind).NoNetwork {
		return c.signalled(ctx, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
	}
	return c.stoppably(ctx, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
}

// do runs the command o for this TV.
func (c *command) do(ctx context.Context, o op, rest []string, tv *config.Dict) int {
	switch o {
	case opStatus:
		return c.status(ctx)
	case opStatusJSON:
		return c.statusJSON(ctx, tv, slices.Contains(rest, "--target"), slices.Contains(rest, "--remote-controls"))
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
		if code := c.on(ctx); code != 0 {
			return code
		}
		return c.linkedReceiverPower(ctx, tv, true)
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
	case opShow:
		return c.show(ctx, rest)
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
