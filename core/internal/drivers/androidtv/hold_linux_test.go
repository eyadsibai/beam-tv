package androidtv

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

// Drop acknowledgments separately for the start and for the release, after
// the preceding key was acknowledged. Neither may outlive the original pipe.
func TestHoldLostConnection(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	t.Setenv("BEAM_TEST_KEY_WAIT", "1")
	for _, lost := range []string{"hold HOME", "release HOME"} {
		t.Run(lost, func(t *testing.T) {
			gate := simkit.NewGate()
			tv, d := pairedWith(t, nil, atvremote.Options{Gate: gate})
			p := pipeUntil(t, t.Context(), d)
			first := "key ENTER"
			if lost == "release HOME" {
				first = "hold HOME"
			}
			p.send(first)
			eventually(t, "first key", func() bool { return len(pressed(tv)) == 1 })
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := p.s.r.Link().Settled(ctx); err != nil {
				t.Fatal(err)
			}
			if err := gate.Deafen(); err != nil {
				t.Fatal(err)
			}
			p.send(lost)
			if err := p.soon(lost); !errors.Is(err, device.ErrUnreachable) {
				t.Fatalf("lost %s: %v", lost, err)
			}
			if err := gate.Hear(); err != nil {
				t.Fatal(err)
			}
			quiet(t, tv)
			if got := tv.State().Keys; len(got) != 1 || device.SignalsHeld() {
				t.Fatalf("a lost key arrived late or was still held: %+v", got)
			}
		})
	}
}

func TestHoldCommandCannotClaimALostRelease(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	gate := simkit.NewGate()
	tv, d := pairedWith(t, nil, atvremote.Options{Gate: gate})
	done := make(chan error, 1)
	go func() { done <- d.HoldKey(t.Context(), "ENTER", 900*time.Millisecond) }()
	eventually(t, "the start", func() bool { return len(pressed(tv)) == 1 })
	if err := gate.Deafen(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, device.ErrUnreachable) {
			t.Fatalf("reported a lost release as %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the lost release")
	}
}
