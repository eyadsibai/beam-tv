package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const moveUsage = `usage: rimokon -t =FROM move =TO [--off]
Go on watching on another TV: what Rimokon casts, with its queue, a video in
the TV's YouTube app, or another app.
Use exact saved names. The second TV must be on and idle. The first keeps
playing until the second one plays. --off then turns the first one off.
What's in an app other than YouTube goes on from the app's own list there.
An HDMI input or a TV channel can't be moved.
`

func (b *beam) movePlayback(ctx context.Context, args []string) int {
	if len(args) == 1 && helpFlag(args) != "" {
		fmt.Fprint(b.stdout, moveUsage)
		return 0
	}
	off := false
	if i := slices.Index(args, "--off"); i >= 0 {
		off, args = true, slices.Delete(slices.Clone(args), i, i+1)
	}
	if len(args) != 1 || !b.explicitTVSet || b.explicitSpSet || !strings.HasPrefix(b.explicitTV, "=") || !strings.HasPrefix(args[0], "=") {
		return b.die(strings.TrimSpace(moveUsage))
	}
	from, to := b.explicitTV[1:], args[0][1:]
	if !config.IsName(from) || !config.IsName(to) || from == to {
		return b.die("move needs two different TVs by their exact saved names")
	}
	if off {
		if err := b.turnsOff(from); err != nil {
			return b.failed(err)
		}
	}
	fmt.Fprintf(b.stdout, "Moving playback from %s to %s…\n", from, to)
	return b.stoppablyThen(ctx, holdForCleanUp, func(ctx context.Context) int {
		for _, name := range []string{from, to} {
			if p, err := caster.ControlPresentation(ctx, "status"); err == nil && slices.Contains(p.TVs, name) {
				return b.die(name + " shows a presentation; end it with: rimokon present stop")
			}
		}
		var note string
		var err error
		if on, inApp := caster.On(from); on && !inApp {
			if note, err = caster.MovePlayback(ctx, from, to); err == nil {
				note, err = b.movedCast(ctx, from, note, off)
			}
		} else {
			note, err = b.moveApp(ctx, from, to, off)
		}
		if err != nil {
			return b.failed(err)
		}
		fmt.Fprintln(b.stdout, note)
		return 0
	})
}
