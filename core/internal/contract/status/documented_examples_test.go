//go:build linux || darwin

package status

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDocumentedSleepTimerCommands(t *testing.T) {
	h := newSleep(t)
	h.config(others+"tv.bedroom.kind = 'lg'\ntv.bedroom.host = '127.0.0.77'\n", "")
	h.Beam("-t", "bedroom", "tv", "off", "--in", "1h").WantMatch(0, "bedroom turns off in 1 h, at (?s:.*)", "")
	r := h.Beam("--sleep-timer", "status")
	if r.Code != 0 || !strings.Contains(r.Out, "bedroom turns off in ") || r.Err != "" {
		t.Fatal("the internal status command did not report the bedroom timer")
	}
	r = h.Beam("--sleep-timer", "status", "--json")
	r.Want(0, r.Out, "")
	var timers map[string]struct {
		In int `json:"sleep_in"`
	}
	must(t, json.Unmarshal([]byte(r.Out), &timers))
	if len(timers) != 1 || timers["bedroom"].In < 3500 || timers["bedroom"].In > 3600 {
		t.Fatal("the internal JSON status did not report just the named TV")
	}
	h.Beam("-t", "bedroom", "tv", "off", "--cancel").Want(0, "cancelled bedroom's sleep timer\n", "")
}
