//go:build linux || darwin

package caster

import (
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
