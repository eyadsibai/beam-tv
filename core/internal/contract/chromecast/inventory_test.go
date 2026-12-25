//go:build linux || darwin

package chromecast

import (
	"encoding/json"
	"testing"
)

func TestAllInventoryCastDoesNotLaunchReceiver(t *testing.T) {
	h := newCast(t)
	r := h.With("CAST_HOST=127.0.0.99").Beam("status", "--all", "--json")
	var out struct {
		TVs []struct {
			ID        string
			Reachable bool
			Power     *string
			On        *bool
			App       *string
			Volume    *int
			Muted     *bool
		}
	}
	if err := json.Unmarshal([]byte(r.Out), &out); r.Code != 0 || err != nil || len(out.TVs) != 1 {
		t.Fatalf("inventory: %d %q %q (%v)", r.Code, r.Out, r.Err, err)
	}
	row := out.TVs[0]
	if row.ID != "kitchen" || !row.Reachable || row.Power != nil || row.On != nil || row.Volume == nil || *row.Volume != 30 || row.Muted == nil || *row.Muted || row.App != nil {
		t.Fatalf("Cast observation: %s", r.Out)
	}
	h.Until("the Cast connection to close", func() bool { return h.state().Connections == 0 })
	for _, m := range h.sent() {
		switch m.Type {
		case "CONNECT", "GET_STATUS", "CLOSE", "PING", "PONG":
		default:
			t.Fatalf("inventory sent a non-read-only Cast message: %v", m)
		}
	}
}
