package cli

import (
	"context"
	"fmt"
	"slices"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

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
	if !stoppable[c.kind] {
		return c.signalled(ctx, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
	}
	return c.stoppably(ctx, func(ctx context.Context) int { return c.do(ctx, o, rest, tv) })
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
