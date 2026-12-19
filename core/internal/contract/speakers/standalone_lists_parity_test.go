//go:build linux || darwin

package speakers

import (
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestSpeakers_ListsKindsAtTheSameAddress(t *testing.T) {
	h := contract.New(t)
	h.Config("BEAM_SONOS_arc=127.0.0.1", "BEAM_SPEAKER_den='heos 127.0.0.1 port=1'",
		"BEAM_SPEAKER_study='musiccast 127.0.0.1 port=1'")
	r := h.Beam("speakers")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("speakers: exit %d, stderr %q", r.Code, r.Err)
	}
	rows := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(r.Out), "\n") {
		rows[strings.Join(strings.Fields(line), " ")]++
	}
	for _, want := range []string{"den heos 127.0.0.1", "arc sonos 127.0.0.1", "study musiccast 127.0.0.1"} {
		if rows[want] != 1 {
			t.Errorf("speakers must list %q once: %q", want, r.Out)
		}
	}
}
