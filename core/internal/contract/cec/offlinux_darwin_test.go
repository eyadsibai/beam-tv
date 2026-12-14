package cec

import (
	"encoding/json"
	"strings"
	"testing"
)

// Off Linux every command of an HDMI-CEC TV says it needs Linux, whether or not it's one
// HDMI-CEC has; beam status says it too, and exits 0.
func TestOffLinux_ItNeedsLinux(t *testing.T) {
	const needs = "HDMI-CEC needs Linux (libcec's cec-client); it isn't supported on macOS\n"
	h := newTV(t, "auto")
	for _, args := range [][]string{{"on"}, {"tv", "status"}, {"key"}, {"app", "x"}, {"tv", "dance"}, {"tv", "find"}, {"vol", "loud"}} {
		h.Beam(args...).Want(1, "", "cectv: "+needs)
	}
	h.Beam("status").Want(0, "", "cectv: "+needs)
	h.Beam("adapters").Want(1, "", "beam: "+needs)

	r := h.Beam("status", "--json")
	var status struct{ TV struct{ Reachable *bool } }
	if err := json.Unmarshal([]byte(r.Out), &status); err != nil || r.Code != 0 || r.Err != "" || status.TV.Reachable == nil || *status.TV.Reachable {
		t.Errorf("status --json: exit %d, %q, %q (%v)", r.Code, r.Out, r.Err, err)
	}
	if r := h.Beam("tv", "--help"); r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, "over HDMI-CEC") {
		t.Errorf("tv --help: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	h.wantUntouched()
}
