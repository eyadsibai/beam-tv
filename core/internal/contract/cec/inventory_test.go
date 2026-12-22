//go:build linux

package cec

import (
	"encoding/json"
	"testing"
	"time"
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

// A client that ignores SIGINT for several seconds must not extend the
// inventory's independent read deadline, whether opening the adapter or
// reading its power. It must also have exited before another scan can run.
func TestAllInventoryCECDeadlineIncludesCleanup(t *testing.T) {
	for _, stuck := range []string{"open", "pow"} {
		t.Run(stuck, func(t *testing.T) {
			h := newTV(t, "auto")
			start := time.Now()
			r := h.With("CEC_STUB_HANG="+stuck, "CEC_STUB_HELD_UP=4").Beam("status", "--all", "--json")
			elapsed := time.Since(start)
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
			if row.Reachable || row.Power != nil || row.Volume != nil || row.Muted != nil {
				t.Errorf("unanswered inventory was reported as live: %s", r.Out)
			}
			if elapsed > 5*time.Second {
				t.Errorf("3-second inventory deadline exceeded: %v", elapsed)
			}
			for _, e := range h.log() {
				if e.PID != 0 && isStandIn(e.PID) {
					t.Errorf("client still running after inventory cleanup: %d", e.PID)
				}
			}
			// No orphan or held adapter lock may affect a healthy next read.
			r = h.With(audio20).Beam("status", "--all", "--json")
			if err := json.Unmarshal([]byte(r.Out), &out); r.Code != 0 || err != nil || len(out.TVs) != 1 ||
				!out.TVs[0].Reachable || out.TVs[0].Power == nil || *out.TVs[0].Power != "on" {
				t.Fatalf("the adapter was not released: %d %q %q (%v)", r.Code, r.Out, r.Err, err)
			}
		})
	}
}

// Even differently named CEC adapters share the existing lock. An inventory
// never waits for each adapter in turn past the independent read deadline.
func TestAllInventoryCECBusyAdapterRowsRemainUnknown(t *testing.T) {
	h := newTV(t, "auto")
	h.ConfigTOML("default = 'desk'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n[tv.second]\nkind = 'cec'\nhost = '/dev/cec1'\n")
	release := h.holdAdapter()
	defer release()
	start := time.Now()
	r := h.Beam("status", "--all", "--json")
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the occupied adapter delayed all rows: %v", elapsed)
	}
	var out struct {
		TVs []struct {
			Reachable bool
			Power     *string
		}
	}
	if err := json.Unmarshal([]byte(r.Out), &out); r.Code != 0 || err != nil || len(out.TVs) != 2 {
		t.Fatalf("inventory: %d %q %q (%v)", r.Code, r.Out, r.Err, err)
	}
	for _, row := range out.TVs {
		if row.Reachable || row.Power != nil {
			t.Errorf("busy adapter reported as a live TV: %s", r.Out)
		}
	}
	h.wantUntouched()
}
