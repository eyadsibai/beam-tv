//go:build linux || darwin

package frontend

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The stand-in rimokon behind the Mac app's CI pictures answers what the app asks. When it doesn't, the
// pictures still come out, of an app that's looking for its TV.
func TestMacPicturesStandIn(t *testing.T) {
	h := contract.New(t)
	h.File("bin/stand-in", read(t, "macos", "ci-stub", "beam"), 0o755)
	r := h.Run("stand-in", "status", "--json", "--target")
	var status struct {
		TV struct {
			ID, Endpoint string
			WakeTarget   *string `json:"wake_target"`
			Schedule     struct{ At, Command string }
		}
		Contextual struct {
			Mode, Target string
			Controls     []any
		}
	}
	if err := json.Unmarshal([]byte(r.Out), &status); err != nil || r.Code != 0 {
		t.Fatalf("status: exit %d, %v: %q", r.Code, err, r.Out)
	}
	if status.TV.Endpoint == "" || status.TV.WakeTarget == nil {
		t.Error("the app's remote won't connect without the TV's endpoint and wake_target")
	}
	if status.TV.Schedule.Command == "" || !strings.HasSuffix(status.TV.Schedule.At, ":00Z") {
		t.Errorf("nothing is coming up: %+v", status.TV.Schedule)
	}
	if c := status.Contextual; c.Mode != "basic" || c.Target != status.TV.ID || len(c.Controls) != 0 {
		t.Errorf("Netflix has the remote's keys %+v", c)
	}
	r = h.Run("stand-in", "-t", "="+status.TV.ID, "tv", "pipe", "--target")
	if !strings.Contains(r.Out, `"ready":true`) || !strings.Contains(r.Out, `"endpoint":"`+status.TV.Endpoint+`"`) {
		t.Errorf("the pipe says %q", r.Out)
	}
}
