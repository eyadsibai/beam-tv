package castv2

import (
	"encoding/json"
	"testing"
)

func TestReceiverVolumeKnownForPolicy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		known bool
	}{
		{"missing", nil, false},
		{"invalid", "0.5", false},
		{"negative", json.Number("-0.1"), false},
		{"too high", json.Number("1.1"), false},
		{"valid", json.Number("0.5"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			volume := map[string]any{}
			if tc.name != "missing" {
				volume["level"] = tc.value
			}
			status := parseReceiverStatus(Payload{"status": map[string]any{"volume": volume}})
			if status.VolumeKnown != tc.known {
				t.Fatalf("VolumeKnown = %t, want %t", status.VolumeKnown, tc.known)
			}
		})
	}
}

func TestReceiverUpperVolumePercent(t *testing.T) {
	for _, tc := range []struct {
		level string
		want  int
	}{
		{"0.07", 7}, {"0.0699", 7}, {"0.0701", 8}, {"0.25", 25}, {"0.251", 26}, {"1", 100},
	} {
		status := parseReceiverStatus(Payload{"status": map[string]any{"volume": map[string]any{"level": json.Number(tc.level)}}})
		if got, ok := status.UpperVolumePercent(); !ok || got != tc.want {
			t.Errorf("level %s upper = %d,%t, want %d", tc.level, got, ok, tc.want)
		}
	}
	if _, ok := (ReceiverStatus{Level: 1}).UpperVolumePercent(); ok {
		t.Fatal("defaulted missing volume treated as known")
	}
}
