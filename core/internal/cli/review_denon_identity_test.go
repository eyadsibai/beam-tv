package cli

import (
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/denonavr"
)

func TestReviewReceiverClaimDoesNotFollowChangedTVAPIPort(t *testing.T) {
	sim, err := denonavr.Start(denonavr.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sim.Close)
	st := sim.State()
	st.Power = false
	sim.Set(st)
	sandbox(t, fmt.Sprintf("[tv.den]\nkind='androidtv'\nhost='127.0.0.1'\napi_port=6466\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='%s'\nport=%d\n", sim.Host(), sim.Port()))
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := config.TVs(settings)
	cmd := &command{beam: &beam{settings: settings, stdout: io.Discard, stderr: io.Discard}}
	tv := tvs["den"]
	if code := cmd.linkedReceiverPower(context.Background(), tv, true); code != 0 || !sim.State().Power {
		t.Fatal("initial receiver wake failed")
	}
	changed := tv.Copy()
	changed.Set("api_port", "7466")
	before := len(sim.State().Calls)
	// The other endpoint's successful TV-off operation must not spend this claim.
	if code := cmd.linkedReceiverPower(context.Background(), changed, false); code != 0 {
		t.Fatalf("changed TV off returned %d", code)
	}
	if !sim.State().Power || len(sim.State().Calls) != before {
		t.Fatal("a different TV API endpoint consumed old ownership")
	}
}

func TestReceiverLinkedOffIgnoresStaleOrMissingReceiverConfig(t *testing.T) {
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nspeaker='missing'\nspeaker_power=true\nspeaker_input='TV'\n")
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := config.TVs(settings)
	cmd := &command{beam: &beam{settings: settings, stdout: io.Discard, stderr: io.Discard}}
	if code := cmd.linkedReceiverPower(t.Context(), tvs["den"], false); code != 0 {
		t.Fatalf("TV off depended on stale receiver config: %d", code)
	}
}
