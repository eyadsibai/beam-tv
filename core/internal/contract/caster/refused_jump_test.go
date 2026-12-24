//go:build linux || darwin

package caster

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// A jump the TV refuses ends cast seek with 1 and says so, and cast status goes on by the TV (#782). One
// it refuses while it's paused at the TV itself, as a real LG C1 did, doesn't hide the pause.
func TestLGCastSaysTheTVRefusedAJump(t *testing.T) {
	f := bareFixture(t)
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, LoadTransition: lg.RealLoad(), PausedSeekRefused: true})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	f.configure(tvConfig{"living", "lg", sim.Host()})
	t.Cleanup(f.end)
	const refused = "the TV didn't take the jump"
	f.ok("play", f.video("a.mp4", nil, nil))
	f.untilFor(45*time.Second, object{"state": "playing", "position": func(v any) bool { return num(v) >= 5 }})

	sim.RefuseSeeks(1)
	f.fails(refused, "seek", "25")
	for range 8 {
		time.Sleep(250 * time.Millisecond)
		if st, played := obj(f.ask(object{"cmd": "status"})["state"]), sim.Played(); st["state"] != "playing" || math.Abs(float64(num(st["position"])-played)) > 1.5 {
			t.Errorf("cast status says %v at %v; the TV plays at %d", st["state"], st["position"], played)
		}
	}

	player, err := dlna.FindPlayer(context.Background(), sim.Host(), 0)
	must(t, err)
	must(t, player.Pause(context.Background()))
	f.fails(refused, "seek", "25")
	f.untilFor(3*time.Second, object{"state": "paused", "position": func(v any) bool { return math.Abs(float64(num(v)-sim.Played())) <= 1 }})
	must(t, player.Play(context.Background(), 30*time.Second))
	f.until(object{"state": "playing"})
	f.ok("seek", "25")
	f.until(object{"position": func(v any) bool { return num(v) >= 25 }})
}
