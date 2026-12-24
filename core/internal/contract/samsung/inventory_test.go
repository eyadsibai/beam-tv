//go:build linux || darwin

package samsung

import (
	"encoding/json"
	"os"
	"testing"
)

func TestAllInventorySamsungWithoutPairing(t *testing.T) {
	h := newUnpaired(t)
	h.noMAC()
	before := h.read("config/beam/config.toml")
	h.sim.Set(to{"power": "standby", "clear": true})
	r := h.with("SAMSUNGTV_HOST=127.0.0.99").Beam("status", "--all", "--json")
	var out struct {
		TVs []struct {
			ID        string
			Reachable bool
			Power     *string
			On        *bool
			Volume    *int
		}
	}
	if err := json.Unmarshal([]byte(r.Out), &out); r.Code != 0 || err != nil || len(out.TVs) != 1 {
		t.Fatalf("inventory: %d %q %q (%v)", r.Code, r.Out, r.Err, err)
	}
	row := out.TVs[0]
	if row.ID != "living" || !row.Reachable || row.Power == nil || *row.Power != "standby" || row.On == nil || *row.On || row.Volume != nil {
		t.Fatalf("Samsung standby observation: %s", r.Out)
	}
	st := h.state()
	if st.Paired != 0 || st.Prompts != 0 || len(st.Clients) != 0 || len(st.Keys) != 0 || len(st.Launches) != 0 || st.Power != "standby" {
		t.Fatalf("Samsung was paired, woken, opened or controlled")
	}
	if h.read("config/beam/config.toml") != before {
		t.Error("inventory changed settings")
	}
	if _, err := os.Stat(h.Path("state/beam/learned")); !os.IsNotExist(err) {
		t.Fatalf("inventory changed learned settings: %v", err)
	}
}
