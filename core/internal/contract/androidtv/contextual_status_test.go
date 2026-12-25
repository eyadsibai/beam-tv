//go:build linux || darwin

package androidtv

import (
	"encoding/json"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/remotecontrol"
)

// strip is what the phone's page is told to show for what's on the TV.
func (h *home) strip() remotecontrol.Strip {
	h.t.Helper()
	r := h.Beam("status", "--json", "--remote-controls")
	var got struct{ Contextual remotecontrol.Strip }
	if err := json.Unmarshal([]byte(r.Out), &got); err != nil || r.Code != 0 {
		h.t.Fatalf("exit %d, %v, stdout %q, stderr %q", r.Code, err, r.Out, r.Err)
	}
	return got.Contextual
}

func TestContextualStatusGoesByTheAppInFront(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"app": "com.google.android.youtube.tv"})
	if s := h.strip(); s.Mode != remotecontrol.YouTube || s.Target != "living" || len(s.Controls) != 1 || s.Controls[0].Action != remotecontrol.Search {
		t.Errorf("YouTube in front: %+v", s)
	}
	for _, change := range []to{{"app": "com.example.youtube.tv"}, {"app": "com.google.android.tvlauncher"}, {"app": "com.google.android.youtube.tv", "power": "standby"}} {
		h.sim.Set(change)
		if s := h.strip(); s.Mode != remotecontrol.Basic || len(s.Controls) != 0 {
			t.Errorf("%v: %+v", change, s)
		}
	}
}
