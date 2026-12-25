package lg

import (
	"errors"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	lgsim "github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

// The TV's system acknowledges a volume change at once, and its answer may take longer than a key may stay
// unacknowledged: a network that's gone in between ends nothing.
func TestVolumeChangeAnsweredLater(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	t.Setenv("BEAM_TEST_KEY_WAIT", "1")
	gate, tv, s := gatedTV(t)
	gate.Hold(simkit.Answers)
	presses := keypress.New(func(string) {})
	p := presses.At("key", time.Now())
	defer p.Done()
	answered := make(chan error, 1)
	go func() {
		answered <- s.audioWrite(p.In(t.Context()), "ssap://audio/setMute", map[string]any{"mute": true}, nil)
	}()
	waitUntil(t, "the change", func() bool { return tv.State().Muted })
	time.Sleep(100 * time.Millisecond) // it's acknowledged
	if err := gate.Deafen(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if err := gate.Hear(); err != nil {
		t.Fatal(err)
	}
	gate.Release()
	if err := <-answered; err != nil {
		t.Error(err)
	}
}

// gatedTV is a simulated TV and a session with it, whose network the gate is.
func gatedTV(t *testing.T) (*simkit.Gate, *lgsim.Sim, *session) {
	t.Helper()
	gate := simkit.NewGate()
	tv, err := lgsim.Start(lgsim.Options{Gate: gate})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tv.Close() })
	s, err := New(device.Config{Kind: "lg", Host: tv.Host()}).Connect(t.Context(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return gate, tv, s.(*session)
}

// With volume limits a remote's volume key is a request on the main connection: that one ends too when
// the network can't deliver it, and the change never comes.
func TestVolumeChangeNeverComesLate(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	t.Setenv("BEAM_TEST_KEY_WAIT", "1")
	gate, tv, s := gatedTV(t)
	presses := keypress.New(func(string) {})
	if err := gate.Deafen(); err != nil {
		t.Fatal(err)
	}
	p := presses.At("key", time.Now())
	defer p.Done()
	began := time.Now()
	err := s.audioWrite(p.In(t.Context()), "ssap://audio/setMute", map[string]any{"mute": true}, nil)
	if took := time.Since(began); !errors.Is(err, device.ErrUnreachable) || took > 3*time.Second {
		t.Errorf("%v after %v", err, took)
	}
	if err := gate.Hear(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if tv.State().Muted {
		t.Error("the TV was muted later")
	}
}
