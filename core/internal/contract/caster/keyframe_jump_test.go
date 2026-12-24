//go:build linux || darwin

package caster

import (
	"math"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

// An LG takes a jump to the keyframe before, as a real one did (#781): cast status goes there within
// 3.5 s and then follows the TV. A jump on by +5 still goes
// forward.
func TestLGCastStatusGoesToTheKeyframe(t *testing.T) {
	f := bareFixture(t)
	load := lg.RealLoad()
	load.SeekBehind, load.Keyframes = 750*time.Millisecond, 10*time.Second
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, LoadTransition: load})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	f.configure(tvConfig{"living", "lg", sim.Host()})
	t.Cleanup(f.end)
	f.ok("play", f.video("a.mp4", nil, nil))
	f.untilFor(45*time.Second, object{"state": "playing", "position": func(v any) bool { return num(v) >= 5 }})
	follows := func(after string, least int) {
		t.Helper()
		for range 12 {
			at, played := num(obj(f.ask(object{"cmd": "status"})["state"])["position"]), sim.Played()
			if math.Abs(float64(at-played)) > 1.5 || played < least {
				t.Errorf("after %s cast status says %d, the TV %d", after, at, played)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	f.ok("seek", "35")
	time.Sleep(3500 * time.Millisecond)
	follows("seek 35", 32)
	f.ok("seek", "40")
	f.untilFor(10*time.Second, object{"position": func(v any) bool { return num(v) >= 43 }})
	f.ok("seek", "+5") // to 48, which lands on 40; then on to 50
	time.Sleep(6 * time.Second)
	follows("seek +5 from 43", 50)
}
