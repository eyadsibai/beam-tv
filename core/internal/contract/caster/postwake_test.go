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
	f.configure(tvConfig{"living", "lg", sim.Host()})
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
	f.configure(tvConfig{"living", "lg", sim.Host()})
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
// though each look takes the TV 2 s to answer (#629). A video it has played before it loads
// another way: STOPPED, then PLAYING at once, though its clock says 0:00 for 7 s as it plays;
// cast status follows the video's clock all the same, and never steps back more than 1 s as it
// goes over to the TV's clock, which lags (#636).
func TestLGCastStatusFollowsTheNewVideoAfterAQueueMove(t *testing.T) {
	f := bareFixture(t)
	load := lg.RealLoad()
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, LoadTransition: load})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	f.configure(tvConfig{"living", "lg", sim.Host()})
	t.Cleanup(f.end)
	f.ok("play", f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil))
	f.untilFor(30*time.Second, object{"state": "playing", "index": 0})
	for _, move := range []struct {
		cmd   []string
		index int
		again bool // the TV has played it before
	}{{[]string{"next"}, 1, false}, {[]string{"prev"}, 0, true}, {[]string{"next"}, 1, true}, {[]string{"jump", "1"}, 0, true}} {
		what := strings.Join(move.cmd, " ")
		f.ok(move.cmd...)
		var st object
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("after %s: never playing video %d: %v", what, move.index+1, st)
			}
			st = obj(f.ask(object{"cmd": "status"})["state"])
			if st["state"] == "playing" && num(st["index"]) == move.index {
				break
			}
		}
		if phase := sim.Loading(); phase != "" && phase != "running" && phase != "still" {
			t.Errorf("after %s: cast status said playing at %v while the TV was still loading (%s)", what, st["position"], phase)
		}
		// Each second, for 4 s (8 s for a video it has played, its clock standing for 7 s from
		// PLAYING): where the new video is, as the TV's own clock has it (not as status's run-on
		// from the TV's last answer would), and as the time since says. For a video it has
		// played, the time since only while its clock says 0:00: status counts on then, a little
		// ahead of the TV's clock, and then goes by the TV's whole seconds as for any load, up
		// to a second behind its clock (under load, 2 s behind the count: #638's aur job)
		// And each quarter second in between: never more than 1 s back from the most it said
		from, began := float64(num(st["position"])), time.Now()
		var read, back []string
		off, most := false, from
		seconds := 4
		if move.again {
			seconds = 8
		}
		for quarter := 1; quarter <= 4*seconds; quarter++ {
			time.Sleep(time.Until(began.Add(time.Duration(quarter) * time.Second / 4)))
			st = obj(f.ask(object{"cmd": "status"})["state"])
			played, elapsed := float64(sim.Played()), time.Since(began).Seconds()
			counts := !move.again || sim.Loading() == "still"
			at := float64(num(st["position"]))
			if at < most-1 {
				back = append(back, fmt.Sprintf("%v at %.2fs, after %v", st["position"], elapsed, most))
			}
			most = max(most, at)
			if quarter%4 != 0 {
				continue
			}
			read = append(read, fmt.Sprintf("%v at %.1fs (the TV: %v)", st["position"], elapsed, played))
			if st["state"] != "playing" || counts && math.Abs(at-from-elapsed) > 1.5 || math.Abs(at-played) > 1.5 {
				off = true
			}
		}
		t.Logf("after %s: from %v, it read %s", what, from, strings.Join(read, ", "))
		if off {
			t.Errorf("after %s: cast status didn't follow the TV's clock: from %v, it read %s", what, from, strings.Join(read, ", "))
		}
		if len(back) > 0 {
			t.Errorf("after %s: cast status stepped back more than 1 s: %s (it read %s)", what, strings.Join(back, "; "), strings.Join(read, ", "))
		}
	}
}

// An LG's renderer taken elsewhere as it plays answers as a real one's did (lg.RealLoad, #645):
// it plays on from there, its clock going on 1.5 s after the seek. After prev starts a video over
// (as it's over 10 s in), and after a seek to 0:20, cast status goes on from there, though the
// caster doesn't believe the TV for 4 s: read each quarter second for 8 s, it's never ahead of
// the time since the seek, never more than 1.5 s from the TV's own clock, never steps back more
// than 1 s, and never stands for more than 1.5 s.
func TestLGCastStatusGoesOnAfterASeek(t *testing.T) {
	f := bareFixture(t)
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, LoadTransition: lg.RealLoad()})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	f.configure(tvConfig{"living", "lg", sim.Host()})
	t.Cleanup(f.end)
	f.ok("play", f.video("a.mp4", nil, nil))
	f.untilFor(45*time.Second, object{"state": "playing", "position": func(v any) bool { return num(v) >= 11 }})
	for _, move := range []struct {
		cmd []string
		to  float64
	}{{[]string{"prev"}, 0}, {[]string{"seek", "20"}, 20}} {
		what := strings.Join(move.cmd, " ")
		f.ok(move.cmd...)
		began := time.Now()
		var read, off []string
		last, same := -1.0, 0
		for quarter := 1; quarter <= 32; quarter++ {
			time.Sleep(time.Until(began.Add(time.Duration(quarter) * time.Second / 4)))
			st := obj(f.ask(object{"cmd": "status"})["state"])
			played, elapsed := float64(sim.Played()), time.Since(began).Seconds()
			at := float64(num(st["position"]))
			line := fmt.Sprintf("%v at %.2fs (the TV: %v)", st["position"], elapsed, played)
			read = append(read, line)
			if at == last {
				same++
			} else {
				same = 0
			}
			if st["state"] != "playing" || num(st["index"]) != 0 || at > move.to+elapsed+0.5 || math.Abs(at-played) > 1.5 ||
				last >= 0 && at < last-1 || same >= 6 {
				off = append(off, line)
			}
			last = at
		}
		t.Logf("after %s: it read %s", what, strings.Join(read, ", "))
		if len(off) > 0 {
			t.Errorf("after %s, cast status didn't go on from %g: %s (it read %s)", what, move.to, strings.Join(off, "; "), strings.Join(read, ", "))
		}
	}
}
