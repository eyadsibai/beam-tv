package cli

import (
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/denonavr"
)

// Exercise the receiver boundary after a successful CEC power action.
// Even an exactly selected logical target cannot prove receiver continuity.
func TestReviewReceiverCECTargetIdentity(t *testing.T) {
	sim, err := denonavr.Start(denonavr.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sim.Close)
	st := sim.State()
	st.Power = false
	sim.Set(st)
	sandbox(t, fmt.Sprintf("[tv.den]\nkind='cec'\nhost='/dev/cec0'\naddr=0\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='%s'\nport=%d\n", sim.Host(), sim.Port()))
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := config.TVs(settings)
	cmd := &command{beam: &beam{settings: settings, stdout: io.Discard, stderr: io.Discard}}
	tv := tvs["den"]
	if code := cmd.linkedReceiverPower(context.Background(), tv, true); code != 0 || !sim.State().Power {
		t.Fatalf("initial receiver wake failed (%d)", code)
	}
	before := len(sim.State().Calls)
	changed := tv.Copy()
	changed.Set("addr", "4")
	if code := cmd.linkedReceiverPower(context.Background(), changed, false); code != 0 {
		t.Fatalf("changed CEC off failed (%d)", code)
	}
	if !sim.State().Power || len(sim.State().Calls) != before {
		t.Fatal("another CEC logical target contacted or stopped the receiver")
	}
	tv.Set("addr", "0x0")
	if code := cmd.linkedReceiverPower(context.Background(), tv, false); code != 0 || !sim.State().Power || len(sim.State().Calls) != before {
		t.Fatalf("even the same logical target must leave the receiver alone: %d", code)
	}
}

func TestReceiverAmbiguousTVIdentityMakesNoReceiverRequest(t *testing.T) {
	sim, err := denonavr.Start(denonavr.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sim.Close)
	for _, tc := range []struct{ kind, host string }{{"cec", "auto"}, {"cec", ""}, {"lg", "localhost"}, {"lg", "0.0.0.0"}} {
		t.Run(tc.kind+"-"+tc.host, func(t *testing.T) {
			sandbox(t, fmt.Sprintf("[tv.den]\nkind='%s'\nhost='%s'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='%s'\nport=%d\n", tc.kind, tc.host, sim.Host(), sim.Port()))
			settings, err := config.Settings()
			if err != nil {
				t.Fatal(err)
			}
			_, tvs := config.TVs(settings)
			cmd := &command{beam: &beam{settings: settings, stdout: io.Discard, stderr: io.Discard}}
			if code := cmd.linkedReceiverPower(context.Background(), tvs["den"], true); code == 0 || len(sim.State().Calls) != 0 {
				t.Fatalf("ambiguous TV target was allowed to direct AVR power: %d, %v", code, sim.State().Calls)
			}
		})
	}
}
