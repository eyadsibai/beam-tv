//go:build linux

package cec

import (
	"encoding/json"
	"testing"
)

func TestAllInventoryCECReadsOnly(t *testing.T) {
	h := newTV(t, "auto")
	r := h.With(audio20Muted, "CECTV_ADAPTER=other").Beam("status", "--all", "--json")
	var out struct {
		TVs []struct {
			ID        string
			Reachable bool
			Power     *string
			On        *bool
			Volume    *int
			Muted     *bool
		}
	}
	if err := json.Unmarshal([]byte(r.Out), &out); r.Code != 0 || err != nil || len(out.TVs) != 1 {
		t.Fatalf("inventory: %d %q %q (%v)", r.Code, r.Out, r.Err, err)
	}
	row := out.TVs[0]
	if row.ID != "desk" || !row.Reachable || row.Power == nil || *row.Power != "on" || row.On == nil || !*row.On || row.Volume == nil || *row.Volume != 20 || row.Muted == nil || !*row.Muted {
		t.Fatalf("CEC observation: %s", r.Out)
	}
	h.wantSent(withSelf("pow 0", "gas")...)
	h.wantRuns(held)
}

func TestAllInventoryCECPartialPower(t *testing.T) {
	h := newTV(t, "auto")
	r := h.With("CEC_STUB_HANG=gas", "CEC_STUB_POWER=standby").Beam("status", "--all", "--json")
	var out struct {
		TVs []struct {
			Reachable bool
			Power     *string
			Volume    *int
			Muted     *bool
		}
	}
	if err := json.Unmarshal([]byte(r.Out), &out); r.Code != 0 || err != nil || len(out.TVs) != 1 {
		t.Fatalf("inventory: %d %q %q (%v)", r.Code, r.Out, r.Err, err)
	}
	row := out.TVs[0]
	if !row.Reachable || row.Power == nil || *row.Power != "standby" || row.Volume != nil || row.Muted != nil {
		t.Fatalf("lost answered CEC power or invented audio: %s", r.Out)
	}
	h.wantSent("pow 0", "self", "gas")
}
