//go:build linux

package web

import (
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// A command run for a press never has a TV ask whether to pair: the page says what to do on the computer.
// (An LG's keys and text go through the pipe, which still pairs when it opens.)
func TestPressesNeverPair(t *testing.T) {
	const says = "The TV isn't paired. On the computer, run: rimokon pair"
	for _, kind := range []string{"lg", "samsung"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			w := newRemote(t)
			w.Home = w.Without("BEAM_TEST_KEY_WAIT")
			var prompts func() int
			host := ""
			contract.NewSim(t, func() (contract.Simulator, error) {
				if kind == "lg" {
					sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), Pairing: "deny"})
					if err == nil {
						host, prompts = sim.Host(), func() int { return sim.State().Prompts }
					}
					return sim, err
				}
				sim, err := samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...), Pairing: "deny"})
				if err == nil {
					host, prompts = sim.Host(), func() int { return sim.State().Prompts }
				}
				return sim, err
			})
			w.ConfigTOML("default='living'\n[tv.living]\nkind='" + kind + "'\nhost='" + host + "'\n")
			w.Install("cast")
			w.Stub("tv-screen", "exit 1")
			w.start(startWeb{})
			w.status()
			before := -1 // the page's status and its app buttons, which come after it, may have the TV ask
			for before != prompts() {
				before = prompts()
				time.Sleep(2 * time.Second)
			}
			type press struct {
				action string
				body   object
			}
			presses := []press{{"media", object{"cmd": "pause"}}, {"volume", object{"step": "up"}}}
			if kind == "lg" {
				presses = append(presses, press{"volume", object{"mute": true}}) // (a Samsung mutes over DLNA, which needs no pairing)
			} else {
				presses = append(presses, press{"key", object{"key": "up"}})
			}
			for _, p := range presses {
				if j := w.api(p.action, p.body); j["ok"] != false || j["error"] != says {
					t.Errorf("%s: the page is told %v", p.action, j)
				}
			}
			if n := prompts() - before; n != 0 {
				t.Errorf("the TV asked %d times", n)
			}
		})
	}
}
