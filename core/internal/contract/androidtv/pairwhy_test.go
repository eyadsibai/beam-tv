//go:build linux || darwin

package androidtv

import (
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// rimokon pair says what was seen, the likely cause where that's a guess, and one thing to do (#758).
func TestPairSaysWhy_ThePortRefuses(t *testing.T) {
	eachPairingWith(t, atvremote.Options{PairShut: true}, func(t *testing.T, h *home, args []string) {
		h.Beam(args...).Want(1, "", errf("can't reach an Android TV at %s (connection refused). Is it on?", h.host)+
			"The TV's address answers, but refuses the port to pair at.\nLikely: the TV is in standby or still starting.\n"+
			"Try: turn it on, wait a minute, and run it again.\n")
	})
}
