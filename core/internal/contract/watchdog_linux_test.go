package contract

import "testing"

// Linux's watchdog finds processes by HOME and does not register groups.
func TestProcessStopForgetsGroup(t *testing.T) {
	_, messages := stopWithWatchdogMessages(t)
	if messages != "" {
		t.Errorf("unexpected watchdog group messages: %q", messages)
	}
}
