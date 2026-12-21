//go:build linux || darwin

package caster

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

// An LG can answer SSAP while its DLNA renderer is still booting. The real
// caster must keep looking rather than give up after its first retry.
func TestLGCastFindsLateRendererAfterWake(t *testing.T) {
	f := bareFixture(t)
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, DLNAWakeDelay: 35 * time.Second})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	f.configure(tvConfig{"living", "lg " + sim.Host()})
	t.Cleanup(f.end)
	// Pair while the TV is already on, then verify SSAP responds immediately
	// after a full power cycle, before the renderer's delayed availability.
	if r := f.Beam("vol"); r.Code != 0 {
		t.Fatalf("pair LG simulator: %+v", r)
	}
	must(t, sim.Set(object{"power": "off"}))
	woke := time.Now()
	must(t, sim.Set(object{"power": "on"}))
	if r := f.Beam("status"); r.Code != 0 || !strings.Contains(r.Out, "Active") {
		t.Fatalf("LG must report Active after wake: %+v", r)
	}
	f.ok("play", f.video("postwake.mp4", nil, nil))
	st := f.untilFor(65*time.Second, object{"state": func(v any) bool { return v == "playing" || v == "error" }})
	if st["state"] != "playing" {
		t.Fatalf("cast did not wait for the LG renderer: %v", st)
	}
	if elapsed := time.Since(woke); elapsed < 35*time.Second {
		t.Errorf("renderer accepted a cast before the simulated 35-second delay: %s", elapsed)
	}
	if got := count(sim.State().DLNA.Actions, "SetAVTransportURI"); got != 1 {
		t.Errorf("renderer loaded the video %d times, want once", got)
	}
}

func TestLGCastTracksPlayingWithFrozenClock(t *testing.T) {
	f := bareFixture(t)
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, DLNAStreamReads: true})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	f.configure(tvConfig{"living", "lg " + sim.Host()})
	t.Cleanup(f.end)
	sim.ClockStands(true)
	// The local converter produces a continuous stream with no network source.
	f.Stub("ffmpeg", `while :; do printf '%01024d' 0; sleep 0.05; done`)
	f.ok("play", f.video("converted.avi", nil, aviProbe()))
	f.until(object{"state": "playing", "mode": "stream"})
	if sim.State().DLNA.State != "PLAYING" {
		t.Fatal("LG renderer is not playing")
	}
	f.untilFor(26*time.Second, object{"state": "playing", "position": func(v any) bool { return num(v) >= 10 }})
}

// An LG's renderer loads each video as a real one's does (lg.RealLoad): for a moment it still
// says PLAYING at 0:00, then STOPPED, then TRANSITIONING, its replies slow. After a move in the
// queue, cast status says starting until the TV plays the new video, then follows its clock,
// though each look takes the TV 2 s to answer (#629).
func TestLGCastStatusFollowsTheNewVideoAfterAQueueMove(t *testing.T) {
	f := bareFixture(t)
	load := lg.RealLoad()
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, LoadTransition: load})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	f.configure(tvConfig{"living", "lg " + sim.Host()})
	t.Cleanup(f.end)
	f.ok("play", f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil))
	f.untilFor(30*time.Second, object{"state": "playing", "index": 0})
	for _, move := range []struct {
		cmd   string
		index int
	}{{"next", 1}, {"prev", 0}} {
		f.ok(move.cmd)
		var st object
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("after %s: never playing video %d: %v", move.cmd, move.index+1, st)
			}
			st = obj(f.ask(object{"cmd": "status"})["state"])
			if st["state"] == "playing" && num(st["index"]) == move.index {
				break
			}
		}
		if phase := sim.Loading(); phase != "" && phase != "running" {
			t.Errorf("after %s: cast status said playing at %v while the TV was still loading (%s)", move.cmd, st["position"], phase)
		}
		// Each second, for 4 s: where the new video is, as the TV's own clock has it (not as
		// status's run-on from the TV's last answer would), and as the time since says
		from, began := float64(num(st["position"])), time.Now()
		var read []string
		off := false
		for second := 1; second <= 4; second++ {
			time.Sleep(time.Until(began.Add(time.Duration(second) * time.Second)))
			st = obj(f.ask(object{"cmd": "status"})["state"])
			played, elapsed := float64(sim.Played()), time.Since(began).Seconds()
			at := float64(num(st["position"]))
			read = append(read, fmt.Sprintf("%v at %.1fs (the TV: %v)", st["position"], elapsed, played))
			if st["state"] != "playing" || math.Abs(at-from-elapsed) > 1.5 || math.Abs(at-played) > 1.5 {
				off = true
			}
		}
		t.Logf("after %s: from %v, it read %s", move.cmd, from, strings.Join(read, ", "))
		if off {
			t.Errorf("after %s: cast status didn't follow the TV's clock: from %v, it read %s", move.cmd, from, strings.Join(read, ", "))
		}
	}
}
