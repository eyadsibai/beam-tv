package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// beam adapters [--json]: the HDMI-CEC adapters on this computer, one a line (its port, for
// BEAM_TV_<name>="cec <port>", and its type) or as JSON, as the Python cectv's find listed
// them. It needs no TV set up, and beam setup finds what to offer with it. The bash beam has
// none of its own, so it's Go's even with BEAM_NO_CORE=1 (run).

// adaptersForm says whether the words are beam adapters.
func adaptersForm(words []string) bool { return len(words) > 0 && words[0] == "adapters" }

// adapters runs beam adapters with its arguments. cec-client runs meanwhile, holding the
// adapter: a signal that ends beam stops it first.
func (b *beam) adapters(ctx context.Context, args []string) int {
	if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
		fmt.Fprintln(b.stderr, "beam: usage: beam adapters [--json]")
		return 2
	}
	drv, err := device.Open(device.Config{Kind: "cec"})
	if err == nil {
		var stop func()
		var caught func() int
		ctx, stop, caught = b.untilStopped(ctx)
		defer stop()
		err = drv.(device.ToolCommander).ToolCommand(ctx, "find", args, b.stdout)
		if sig := caught(); sig != 0 {
			return 128 + sig
		}
	}
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			fmt.Fprintf(b.stderr, "beam: %v\n", err)
		}
		return 1
	}
	return 0
}
