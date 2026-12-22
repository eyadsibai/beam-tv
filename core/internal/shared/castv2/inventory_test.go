package castv2

import (
	"encoding/json"
	"testing"
)

func TestInventoryReceiverFieldPresence(t *testing.T) {
	st := parseReceiverStatus(Payload{"status": map[string]any{}})
	if st.LevelKnown || st.MutedKnown || st.Level != 1 || st.Muted {
		t.Fatalf("receiver defaults presented as observed: %+v", st)
	}
	st = parseReceiverStatus(Payload{"status": map[string]any{"volume": map[string]any{"level": json.Number("0"), "muted": false}}})
	if !st.LevelKnown || !st.MutedKnown || st.Level != 0 || st.Muted {
		t.Fatalf("real zero/false fields not observed: %+v", st)
	}
}

func TestInventoryInvalidReceiverVolume(t *testing.T) {
	for _, level := range []json.Number{"-1", "2", "1e100"} {
		st := parseReceiverStatus(Payload{"status": map[string]any{"volume": map[string]any{"level": level}}})
		if st.LevelKnown {
			t.Errorf("invalid level %s was marked observed", level)
		}
	}
}
