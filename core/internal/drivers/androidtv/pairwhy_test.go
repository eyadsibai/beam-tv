package androidtv

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// Each way the TV can turn a pairing down has its cause in the error (#758). Only its status
// tells a wrong code from a pairing it closed; a status that isn't known keeps the old words.
func TestWhyPairingFailed(t *testing.T) {
	const closed = "the TV closed the pairing; try again: rimokon -t living pair"
	for _, tc := range []struct {
		name  string
		set   map[string]any
		cause device.PairCause
		says  string // "" when it names the address
	}{
		{"a code it doesn't take", map[string]any{"reject_secret": true}, device.PairWrongCode, "the TV didn't take that code; try again: rimokon -t living pair"},
		{"closed", map[string]any{"close_pairing": true}, device.PairClosed, closed},
		{"another status", map[string]any{"reject_secret": true, "secret_status": 400}, device.PairUnknown, closed},
		{"no answer to the code", map[string]any{"mute_secret": true}, device.PairUnknown, closed},
		{"closed before a code", map[string]any{"drop_pairing": true}, device.PairUnknown, ""},
		{"refused before a code", map[string]any{"refuse_pairing": 400}, device.PairUnknown, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sim, d := unpaired(t, nil)
			stepTimeout = 2 * time.Second
			set(t, sim, tc.set)
			in, out := typing(sim, right)
			_, err := d.PairWithCode(bg, "", in, out)
			if got := device.PairCauseOf(err); got != tc.cause {
				t.Errorf("cause %v, want %v (%v)", got, tc.cause, err)
			}
			if err == nil || tc.says != "" && (err.Error() != tc.says || !errors.Is(err, device.ErrRefused)) {
				t.Errorf("%v", err)
			}
		})
	}
	if a, ok := device.PairAdviceFor("androidtv", device.PairClosed); !ok || a.Likely == "" || a.Seen != "" {
		t.Errorf("closed: %+v; the error says what was seen, and why is a guess", a)
	}
}

func TestThePairingPortRefuses(t *testing.T) {
	unpaired(t, nil) // for its scratch config
	sim, err := atvremote.Start(atvremote.Options{PairShut: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sim.Close() })
	d := New(device.Config{Name: "living", Kind: "androidtv", Host: sim.Host(),
		Fields: map[string]string{"api_port": strconv.Itoa(sim.APIPort()), "pair_port": strconv.Itoa(sim.PairPort())}}).(*Driver)
	_, err = d.PairWithCode(bg, "", strings.NewReader(""), io.Discard)
	if got := device.PairCauseOf(err); got != device.PairPortShut || !errors.Is(err, device.ErrUnreachable) {
		t.Errorf("cause %v (%v)", got, err)
	}
	if _, ok := device.PairAdviceFor("androidtv", device.PairPortShut); !ok {
		t.Error("no words for it")
	}
}
