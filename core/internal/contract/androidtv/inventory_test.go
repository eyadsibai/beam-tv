//go:build linux || darwin

package androidtv

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

type inventoryTV struct {
	ID        string
	Reachable bool
	Power     *string
	On        *bool
	App       *string
	Volume    *int
	Muted     *bool
}

func allInventory(t *testing.T, h *home) inventoryTV {
	t.Helper()
	r := h.Home.With("ANDROIDTV_HOST=127.0.0.99").Beam("status", "--all", "--json")
	var out struct{ TVs []inventoryTV }
	if err := json.Unmarshal([]byte(r.Out), &out); r.Code != 0 || err != nil || len(out.TVs) != 1 {
		t.Fatalf("inventory: %d %q %q (%v)", r.Code, r.Out, r.Err, err)
	}
	return out.TVs[0]
}

func TestAllInventoryAndroidSavedIdentity(t *testing.T) {
	h := newTV(t)
	row := allInventory(t, h)
	if row.ID != "living" || !row.Reachable || row.On == nil || !*row.On || row.Power == nil || *row.Power != "Active" || row.App == nil || *row.App != launcher || row.Volume == nil || *row.Volume != 25 {
		t.Fatalf("Android observation: %+v", row)
	}
	st := h.state()
	if st.PairConnections != 0 || st.PairRequests != 0 || len(st.Keys) != 0 || len(st.Launches) != 0 {
		t.Fatal("inventory paired or controlled Android TV")
	}
	if _, err := os.Stat(h.Path("state/beam/learned")); !os.IsNotExist(err) {
		t.Fatalf("inventory changed learned settings: %v", err)
	}
	h.wantADB()
	h.sim.Set(to{"volume": nil, "app": ""})
	row = allInventory(t, h)
	if !row.Reachable || row.Volume != nil || row.App != nil || row.Muted != nil {
		t.Fatalf("invented Android fields: %+v", row)
	}
}

func TestAllInventoryAndroidUnpaired(t *testing.T) {
	h := newUnpaired(t, atvremote.Options{})
	row := allInventory(t, h)
	if row.Reachable || row.On != nil || row.Volume != nil || row.App != nil {
		t.Fatalf("invented unpaired Android fields: %+v", row)
	}
	st := h.state()
	if st.PairConnections != 0 || st.Connections != 0 || st.Code != "" {
		t.Fatal("inventory tried to pair Android TV")
	}
	if _, err := os.Stat(h.Path(keys + "/androidtv-cert.pem")); !os.IsNotExist(err) {
		t.Fatalf("inventory created pairing material: %v", err)
	}
}
