package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const moveUsage = `usage: rimokon -t =FROM move =TO
Move a playing file or library video and its queue to another TV.
Use exact saved names. The second TV must be on and idle. The first keeps
playing until the second reports the same video within two seconds.
`

func (b *beam) movePlayback(ctx context.Context, args []string) int {
	if len(args) == 1 && helpFlag(args) != "" {
		fmt.Fprint(b.stdout, moveUsage)
		return 0
	}
	if len(args) != 1 || !b.explicitTVSet || b.explicitSpSet || !strings.HasPrefix(b.explicitTV, "=") || !strings.HasPrefix(args[0], "=") {
		return b.die(strings.TrimSpace(moveUsage))
	}
	from, to := b.explicitTV[1:], args[0][1:]
	if !config.IsName(from) || !config.IsName(to) || from == to {
		return b.die("move needs two different TVs by their exact saved names")
	}
	fmt.Fprintf(b.stdout, "Moving playback from %s to %s…\n", from, to)
	return b.stoppablyThen(ctx, holdForCleanUp, func(ctx context.Context) int {
		note, err := caster.MovePlayback(ctx, from, to)
		if err != nil {
			return b.failed(err)
		}
		fmt.Fprintln(b.stdout, note)
		return 0
	})
}
