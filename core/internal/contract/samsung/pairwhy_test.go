//go:build linux || darwin

package samsung

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

const forgetBeam = "remove Beam from the TV's Settings > General > External Device Manager > Device Connect Manager > Device List, " +
	"then pair again. Deleting Rimokon's token doesn't clear that list.\n"

// rimokon pair says what was seen, the likely cause where that's a guess, and one thing to do (#758).
func TestPairSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  to
		says string
	}{
		{"No", to{"forget": true, "pairing": "deny"}, "samsungtv: pairing failed: {'event': 'ms.channel.unauthorized', 'from': 'host'}\n" +
			"The TV refused this computer.\nTry: " + forgetBeam},
		{"nobody answered", to{"forget": true, "pairing": "timeout"}, "samsungtv: pairing failed: {'event': 'ms.channel.timeOut', 'from': 'host'}\n" +
			"Nobody answered the prompt on the TV.\nTry: accept the prompt on the TV. If none appears, " + forgetBeam},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(tc.set)
			h.Beam("pair").Want(1, prompt, tc.says)
			// The log keeps the reason, not the advice
			if text := h.read(log); !strings.Contains(text, "samsungtv: pairing failed: ") || strings.Contains(text, "Try: ") {
				t.Errorf("beam.log is %q", text)
			}
		})
	}
	t.Run("in standby", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"power": "standby"})
		h.Beam("pair", h.host).Want(1, "", doesntLookOn(h.host)+"The TV is in standby.\nTry: turn it on and run it again.\n")
	})
	t.Run("its port refuses", func(t *testing.T) {
		t.Parallel()
		h := &home{Home: contract.New(t), t: t}
		h.Stub("avahi-resolve", "exit 1") // mDNS finds no TV
		shut := contract.NewSim(t, func() (contract.Simulator, error) {
			return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...), RemoteShut: true})
		})
		h.tv(shut.Host())
		h.Beam("pair").WantMatch(1, regexp.QuoteMeta(prompt), `samsungtv: pairing failed: \[Errno \d+\] Connection refused\nThe TV's address answers, but `+
			`refuses the remote's port\.\nLikely: the TV is still starting\.\nTry: wait a minute and run it again\.\n`)
	})
}

// Doctor says that a saved TV is in standby, and leaves its remote alone (#758).
func TestDoctorSaysStandby(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	if r := h.Beam("doctor"); !strings.Contains(r.Out, "  ! answers: The TV is in standby.  → rimokon -t living tv on\n") {
		t.Errorf("exit %d, %q", r.Code, r.Out)
	}
	h.wantPrompts(0)
	h.wantKeys()
}
