//go:build linux || darwin

package lg

import (
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	lgsim "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// Each way the TV can turn a pairing down has its cause in the error, and words for it; what
// the error says and its kind stay as they were (#758).
func TestWhyPairingFailed(t *testing.T) {
	const failed403 = "pairing refused: 403 User denied access"
	for _, tc := range []struct {
		name  string
		opts  lgsim.Options
		cause device.PairCause
		kind  error
		says  string // "" when it names the address
	}{
		{"No", lgsim.Options{Pairing: "deny"}, device.PairDenied, device.ErrRefused, failed403},
		{"the remote's port refuses", lgsim.Options{RemoteShut: true}, device.PairPortShut, device.ErrUnreachable, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ownConfig(t)
			t.Setenv("LGTV_HOST", "")
			sim, err := lgsim.Start(tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sim.Close() })
			d := New(device.Config{Name: "living", Kind: "lg", Host: sim.Host()}).(*Driver)
			d.PromptTo(io.Discard)
			_, err = d.Connect(t.Context(), device.PairAgain)
			if got := device.PairCauseOf(err); got != tc.cause {
				t.Errorf("cause %v, want %v (%v)", got, tc.cause, err)
			}
			if !errors.Is(err, tc.kind) || tc.says != "" && err.Error() != tc.says {
				t.Errorf("%v", err)
			}
			if _, ok := device.PairAdviceFor("lg", tc.cause); !ok {
				t.Error("no words for it")
			}
		})
	}
}

// A prompt that nobody answered is one the TV said it showed; a TV that said nothing at all
// hasn't shown any, as far as this computer knows.
func TestAPromptNobodyAnswered(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
		want  device.PairCause
	}{
		{"a prompt", `{"type":"response","id":"register","payload":{"pairingType":"PROMPT"}}`, device.PairUnanswered},
		{"silence", "", device.PairUnknown},
		{"another error", `{"type":"error","id":"register","error":"500 Application error"}`, device.PairUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tv := &TV{events: make(chan message, 1), done: make(chan struct{}), say: io.Discard}
			if tc.reply != "" {
				v, _ := py.Load([]byte(tc.reply))
				tv.events <- py.AsObject(v)
			}
			err := tv.awaitRegistration(false, filepath.Join(t.TempDir(), "key"), 200*time.Millisecond)
			if got := device.PairCauseOf(err); got != tc.want {
				t.Errorf("cause %v, want %v (%v)", got, tc.want, err)
			}
			if tc.want != device.PairUnknown {
				if _, ok := device.PairAdviceFor("lg", tc.want); !ok {
					t.Error("no words for it")
				}
			}
		})
	}
}
