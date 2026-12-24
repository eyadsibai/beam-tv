//go:build linux || darwin

package caster

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

const (
	waking  = "Waking the TV…"
	waiting = "Waiting for the TV's player…"
)

// lgJustOn is a paired LG that was turned on this moment: it answers its remote already, and its
// renderer in delay from now.
func lgJustOn(t *testing.T, delay time.Duration) (f *fixture, sim *lg.Sim, on time.Time) {
	t.Helper()
	f = bareFixture(t)
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, DLNAWakeDelay: delay})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	f.configure(tvConfig{"living", "lg", sim.Host()})
	t.Cleanup(f.end)
	if r := f.Beam("vol"); r.Code != 0 {
		t.Fatalf("pair LG simulator: %+v", r)
	}
	must(t, sim.Set(object{"power": "off"}))
	on = time.Now()
	must(t, sim.Set(object{"power": "on"}))
	return f, sim, on
}

// watch reads status until it says one of these states, and returns what it said on the way
// ("state: message", each once in a row), and when.
func (f *fixture) watch(states ...string) (said []string, at []time.Time) {
	f.t.Helper()
	for end := time.Now().Add(45 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		st := obj(f.ask(object{"cmd": "status"})["state"])
		now := text(st["state"]) + ": " + text(st["message"])
		if len(said) == 0 || said[len(said)-1] != now {
			said, at = append(said, now), append(at, time.Now())
		}
		if slices.Contains(states, text(st["state"])) {
			return said, at
		}
	}
	f.t.Fatalf("never %q: %q", states, said)
	return nil, nil
}

func loads(sim *lg.Sim) int { return count(sim.State().DLNA.Actions, "SetAVTransportURI") }

// An LG that's on but whose renderer doesn't answer yet isn't woken: the video goes to it as soon
// as the renderer is there (#690).
func TestCastToAnLGThatsOnDoesntWakeIt(t *testing.T) {
	const delay = 7 * time.Second
	f, sim, on := lgJustOn(t, delay)
	f.ok("play", f.video("a.mp4", nil, nil))
	said, at := f.watch("starting", "playing", "error")
	if last := said[len(said)-1]; strings.HasPrefix(last, "error") || slices.Contains(said, "preparing: "+waking) || !slices.Contains(said, "preparing: "+waiting) {
		t.Errorf("status said %q", said)
	}
	if late := at[len(at)-1].Sub(on.Add(delay)); late < 0 || late > 2*time.Second {
		t.Errorf("the video went to the TV %v after its player was there", late)
	}
	if runs := f.beamRuns(); len(runs) != 0 {
		t.Errorf("beam was run: %q", runs)
	}
	f.until(object{"state": "playing"})
	if n := loads(sim); n != 1 {
		t.Errorf("%d loads", n)
	}
}

// One that's off, or on without its picture, is woken as ever, and no later: its power is asked
// while the search for its renderer still runs.
func TestCastToAnLGThatsntOnWakesIt(t *testing.T) {
	for _, power := range []string{"off", "Active Standby", "Screen Off"} {
		t.Run(power, func(t *testing.T) {
			f, sim, _ := lgJustOn(t, 7*time.Second)
			must(t, sim.Set(object{"power": power}))
			start := time.Now()
			f.ok("play", f.video("a.mp4", nil, nil))
			f.Until("the TV to be woken", func() bool { return slices.Contains(f.beamRuns(), "living|tv on") })
			t.Logf("woken %.2f s after the cast", time.Since(start).Seconds())
			if after := time.Since(start); after > 4500*time.Millisecond {
				t.Errorf("woken %v after the cast", after)
			}
			if power == "off" {
				must(t, sim.Set(object{"power": "on"})) // the stand-in for beam can't
			}
			if said, _ := f.watch("starting", "playing", "error"); !slices.Contains(said, "preparing: "+waking) || slices.Contains(said, "preparing: "+waiting) {
				t.Errorf("status said %q", said)
			}
			f.until(object{"state": "playing"})
			if runs := f.beamRuns(); !slices.Equal(runs, []string{"living|tv on", "living|wait-tv 45"}) {
				t.Errorf("beam was run: %q", runs)
			}
		})
	}
}

// A renderer that has only just come up may not take its first video. It gets it once more, 3 s
// later, and status says it's starting all along.
func TestCastAgainWhenANewPlayerDoesntTakeTheVideo(t *testing.T) {
	for _, tc := range []struct{ name, fault, why string }{
		{"refused", lg.PlayRefused, "HTTP 500, UPnP error 701"}, {"no answer", lg.PlayLost, "the TV hung up"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, sim, _ := lgJustOn(t, 4*time.Second)
			sim.FailLoads(1, tc.fault)
			f.ok("play", f.video("a.mp4", nil, nil))
			f.Until("the first load", func() bool { return loads(sim) == 1 })
			first := time.Now()
			f.until(object{"state": "starting"})
			said, _ := f.watch("playing", "error", "stopped")
			if after := time.Since(first); after < 2900*time.Millisecond {
				t.Errorf("playing %v after the first load", after)
			}
			if want := []string{"starting: Starting on the TV…", "playing: "}; !slices.Equal(said, want) {
				t.Errorf("status said %q", said)
			}
			if n := loads(sim); n != 2 {
				t.Errorf("%d loads", n)
			}
			if log := f.daemonLog(); !strings.Contains(log, "didn't take the video ("+tc.why+")") {
				t.Errorf("the log doesn't say why:\n%s", log)
			}
		})
	}
}

// Once more, not on and on; and a renderer that answered at once isn't new.
func TestCastAgainIsOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay time.Duration
		loads int
	}{{"a new player", 4 * time.Second, 2}, {"one that was there", 0, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			f, sim, _ := lgJustOn(t, tc.delay)
			sim.FailLoads(9, lg.PlayRefused)
			f.ok("play", f.video("a.mp4", nil, nil))
			if st := f.until(object{"state": "error"}); st["message"] != "The TV refused the video" {
				t.Errorf("status says %q", st["message"])
			}
			time.Sleep(4 * time.Second)
			if n := loads(sim); n != tc.loads {
				t.Errorf("%d loads, want %d", n, tc.loads)
			}
		})
	}
}

// A stop between the two loads is the end of it.
func TestAStopEndsTheWaitForTheSecondLoad(t *testing.T) {
	f, sim, _ := lgJustOn(t, 4*time.Second)
	sim.FailLoads(1, lg.PlayRefused)
	f.ok("play", f.video("a.mp4", nil, nil))
	f.Until("the first load", func() bool { return loads(sim) == 1 })
	start := time.Now()
	f.ok("stop")
	if after := time.Since(start); after > 2*time.Second {
		t.Errorf("the stop took %v", after)
	}
	f.until(object{"state": "stopped"})
	time.Sleep(4 * time.Second)
	if n := loads(sim); n != 1 {
		t.Errorf("%d loads", n)
	}
}

// In a broadcast only the TV that didn't take it waits.
func TestBroadcastAgainToANewPlayer(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	f := newFixture(t, "living")
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, DLNAWakeDelay: 5 * time.Second})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	f.configure(tvConfig{"den", "lg", sim.Host()}, tvConfig{"living", "dlna", f.tv.Host()})
	if r := f.With("BEAM_TV=den").Beam("vol"); r.Code != 0 {
		t.Fatalf("pair LG simulator: %+v", r)
	}
	must(t, sim.Set(object{"power": "off"}))
	must(t, sim.Set(object{"power": "on"}))
	sim.FailLoads(1, lg.PlayRefused)
	start := time.Now()
	f.ok("play", f.video("a.mp4", nil, nil), "--all")
	f.Until("the living room to play", func() bool { return f.tv.State().State == "PLAYING" })
	if after := time.Since(start); after > 4*time.Second {
		t.Errorf("the TV that takes it had it after %v", after)
	}
	f.Until("the den's first load", func() bool { return loads(sim) == 1 })
	f.groupStates(object{"living": "playing", "den": "starting"})
	f.groupStates(object{"living": "playing", "den": "playing"})
	if n, other := loads(sim), count(f.tv.State().Actions, "SetAVTransportURI"); n != 2 || other != 1 {
		t.Errorf("%d loads in the den and %d in the living room, want 2 and 1", n, other)
	}
	if runs := f.beamRuns(); len(runs) != 0 {
		t.Errorf("beam was run: %q", runs)
	}
	f.ok("stop")
}
