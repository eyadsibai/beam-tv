//go:build linux

package web

import (
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// Neither opening the page nor a press has a TV ask whether to pair: the page says what to do on the computer.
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
			if tv := w.status()["tv"].(object); kind == "lg" && tv["paired"] != false {
				t.Errorf("the page knows %v", tv)
			}
			time.Sleep(2 * time.Second) // the app buttons are asked for after it
			type press struct {
				action string
				body   object
			}
			presses := []press{{"key", object{"key": "up"}}, {"media", object{"cmd": "pause"}}, {"volume", object{"step": "up"}}}
			if kind == "lg" {
				presses = append(presses, press{"volume", object{"mute": true}}) // (a Samsung mutes over DLNA, which needs no pairing)
				presses = append(presses, press{"type", object{"text": "hi"}})
			}
			for _, p := range presses {
				if j := w.api(p.action, p.body); j["ok"] != false || j["error"] != says {
					t.Errorf("%s: the page is told %v", p.action, j)
				}
			}
			if n := prompts(); n != 0 {
				t.Errorf("the TV asked %d times", n)
			}
		})
	}
}
