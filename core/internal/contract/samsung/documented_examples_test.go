//go:build linux || darwin

package samsung

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/samsung"
)

func TestDocumentedHoldKey(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"record_key_actions": true})
	h.Beam("tv", "key", "--hold", "1s", "RIGHT").Want(0, "", "")
	edges := h.wantKeyActions(
		samsung.KeyAction{Command: "Press", Key: "KEY_RIGHT"},
		samsung.KeyAction{Command: "Release", Key: "KEY_RIGHT"},
	)
	if duration := edges[1].At - edges[0].At; duration < 0.9 {
		t.Errorf("the documented hold lasted %.3fs instead of a second", duration)
	}
}
