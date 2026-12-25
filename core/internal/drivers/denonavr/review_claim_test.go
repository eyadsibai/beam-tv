package denonavr

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	simavr "github.com/eyadsibai/rimokon/core/internal/sim/denonavr"
)

func TestReviewStaleInitialPowerCannotEarnClaim(t *testing.T) {
	s, sim := receiver(t)
	state := sim.State()
	state.Power, state.Input = true, "TV"
	sim.Set(state)
	// A pending unsolicited standby event precedes the real current power reply.
	sim.Reply("PW?", "PWSTANDBY\rPWON\r")
	sim.Reply("PWON", "PWON\r") // receiver was already on; effect is idempotent
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	if err := s.LinkPower(t.Context(), link, true); err != nil {
		t.Fatal(err)
	}
	sim.Reply("PW?", "PWON\r")
	before := len(sim.State().Calls)
	if err := s.LinkPower(t.Context(), link, false); err != nil {
		t.Fatal(err)
	}
	if !sim.State().Power {
		t.Fatal("an already-on receiver was put in standby from a stale event")
	}
	if len(sim.State().Calls) != before {
		t.Fatal("TV off contacted the already-on receiver")
	}
}

func TestReviewReplacementReceiverAtSameEndpointCannotInheritClaim(t *testing.T) {
	s, sim := receiver(t)
	state := sim.State()
	state.Power = false
	sim.Set(state)
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	if err := s.LinkPower(t.Context(), link, true); err != nil {
		t.Fatal(err)
	}
	host, port := sim.Host(), sim.Port()
	sim.Close()
	replacement, err := simavr.Start(simavr.Options{Host: host, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(replacement.Close)
	replaced := replacement.State()
	replaced.Power, replaced.Input = true, "TV"
	replacement.Set(replaced)
	if err := s.LinkPower(t.Context(), link, false); err != nil {
		t.Fatal(err)
	}
	if !replacement.State().Power || len(replacement.State().Calls) != 0 {
		t.Fatal("a separately powered-on replacement receiver inherited the old endpoint's claim")
	}
}

func TestReceiverLinkedOffNeverDialsOrCreatesDurableClaim(t *testing.T) {
	s, sim := receiver(t)
	st := sim.State()
	st.Power = false
	sim.Set(st)
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	if err := s.LinkPower(t.Context(), link, true); err != nil {
		t.Fatal(err)
	}
	if !sim.State().Power || sim.State().Input != "TV" {
		t.Fatal("opted-in wake and input selection did not happen")
	}
	if _, err := os.Stat(filepath.Join(config.StateDir(), "denon-power")); !os.IsNotExist(err) {
		t.Error("an unverified durable power claim was created")
	}
	old := dialReceiver
	t.Cleanup(func() { dialReceiver = old })
	dials := 0
	dialReceiver = func(ctx context.Context, network, address string) (net.Conn, error) {
		dials++
		return old(ctx, network, address)
	}
	before := len(sim.State().Calls)
	if err := s.LinkPower(t.Context(), link, false); err != nil {
		t.Fatal(err)
	}
	if dials != 0 || len(sim.State().Calls) != before || !sim.State().Power {
		t.Fatal("TV off contacted or stopped the receiver")
	}
	if err := s.Power(t.Context(), false); err != nil || sim.State().Power {
		t.Fatalf("explicit receiver standby failed: %v", err)
	}
}

func TestReviewSimulatorRefusesWildcard(t *testing.T) {
	sim, err := simavr.Start(simavr.Options{Host: "0.0.0.0"})
	if err == nil {
		sim.Close()
		t.Fatal("simulator listened on all interfaces")
	}
}
