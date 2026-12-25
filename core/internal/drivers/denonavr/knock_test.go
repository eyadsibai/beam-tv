package denonavr

import (
	"fmt"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// A knock sends nothing, waits its turn as a command does, and leaves the receiver ready for the next one.
func TestKnock(t *testing.T) {
	s, sim := receiver(t)
	at := device.SpeakerConfig{Kind: "denon-avr", Name: "avr", Host: s.info.Host, Fields: map[string]string{"port": fmt.Sprint(s.port)}}
	if !Knock(t.Context(), at) {
		t.Fatal("the receiver wasn't there")
	}
	if err := s.Mute(t.Context(), true); err != nil {
		t.Errorf("the command after it: %v", err)
	}
	for _, c := range sim.State().Calls {
		if c != "MU?" && c != "MUON" {
			t.Errorf("it was sent %q", c)
		}
	}
	unlock, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if !Knock(t.Context(), at) || time.Since(start) < lockWait/2 {
		t.Errorf("another command has it: taken for gone, or not waited for (%v)", time.Since(start))
	}
	unlock()
	sim.Close()
	if Knock(t.Context(), at) {
		t.Error("nothing is there, and it knocked")
	}
}
