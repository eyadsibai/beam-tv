//go:build linux

package web

import (
	"slices"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// With the real pipe and commands: while the TV is silent the page is told so for each press, and none
// of them comes once it answers again (#760).
func TestPressesNeverComeLate(t *testing.T) {
	const isnt = "The TV isn't answering"
	for _, kind := range []string{"lg", "samsung"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			w := newRemote(t)
			w.Home = w.Without("BEAM_TEST_KEY_WAIT")
			g := simkit.NewGate()
			var did func() []string
			host := ""
			contract.NewSim(t, func() (contract.Simulator, error) {
				if kind == "lg" {
					sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), Gate: g})
					if err == nil {
						host, did = sim.Host(), func() []string { s := sim.State(); return slices.Concat(s.Keys, s.Media) }
					}
					return sim, err
				}
				sim, err := samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...), Gate: g})
				if err == nil {
					host, did = sim.Host(), func() []string { return sim.State().Keys }
				}
				return sim, err
			})
			t.Cleanup(g.Release)
			w.ConfigTOML("default='living'\n[tv.living]\nkind='" + kind + "'\nhost='" + host + "'\n")
			w.Beam("tv", "pair")
			w.Install("cast") // for its status, which has the page know the TV
			w.Stub("tv-screen", "exit 1")
			w.start(startWeb{})
			w.status()
			first := func(key string) {
				t.Helper()
				w.Until(key, func() bool { return w.api("key", object{"key": key})["ok"] == true }) // (a slow computer)
			}
			first("home")
			time.Sleep(500 * time.Millisecond) // an LG that answered just now isn't asked again
			before := did()
			g.Hold(simkit.Both)
			began := time.Now()
			told := make(chan object, 4)
			for range 3 {
				go func() { told <- w.api("key", object{"key": "up", "at": time.Now().UnixMilli()}) }()
			}
			go func() { told <- w.api("media", object{"cmd": "pause"}) }()
			for range 4 {
				if j := <-told; j["ok"] != false || j["error"] != isnt {
					t.Errorf("the page is told %v", j)
				}
			}
			if took := time.Since(began); took > 15*time.Second {
				t.Errorf("it took %v", took)
			}
			g.Release()
			first("down")
			after := did()[len(before):]
			if slices.ContainsFunc(after, func(k string) bool { return k != "DOWN" && k != "KEY_DOWN" }) || len(after) == 0 {
				t.Errorf("the TV got %q", after)
			}
		})
	}
}
