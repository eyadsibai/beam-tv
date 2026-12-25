//go:build linux || darwin

package lg

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// rimokon pair says what was seen, the likely cause where that's a guess, and one thing to do;
// another command refused for the same reason says only what it did (#758).
func TestPairSaysWhy(t *testing.T) {
	const refused = "lgtv: pairing refused: 403 User denied access\n"
	t.Run("No", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"forget": true, "pairing": "deny"})
		h.Beam("pair").Want(1, "", prompt+refused+"The TV refused this computer.\nTry: run it again and choose Yes on the TV.\n")
		h.Beam("vol").Want(1, "", prompt+refused)
	})
	t.Run("its port refuses", func(t *testing.T) {
		t.Parallel()
		h := &home{Home: contract.New(t), t: t}
		h.Stub("avahi-resolve", "exit 1") // mDNS finds no TV
		shut := contract.NewSim(t, func() (contract.Simulator, error) {
			return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), RemoteShut: true})
		})
		h.tvs("living", tvSettings("living", "lg", shut.Host()))
		r := h.Beam("pair")
		if r.Code != 1 || r.Out != "" || !strings.HasPrefix(r.Err, "lgtv: TV at "+shut.Host()+" not reachable (") ||
			strings.Count(r.Err, "Try: ") != 1 || // the advice's
			!strings.HasSuffix(r.Err, ").\nThe TV's address answers, but refuses the remote's port.\n"+
				"Likely: LG Connect Apps (or Mobile TV On) is off, or the TV is in standby.\n"+
				"Try: turn the TV on, then check that setting under Network.\n") {
			t.Errorf("exit %d, %q, %q", r.Code, r.Out, r.Err)
		}
		h.Beam("vol").WantMatch(1, "", unreachable(shut.Host())) // which has no advice to add
	})
}
