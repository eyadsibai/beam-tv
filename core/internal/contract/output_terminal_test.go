//go:build linux || darwin

package contract

import "testing"

func TestOutputTerminalSeparatesStderr(t *testing.T) {
	h := New(t)
	tm := h.OutputTerminal("bash", "-c", "printf 'out\\n'; printf 'err\\n' >&2; exit 7")
	tm.End().Want(7, "", "err\n")
	if screen := tm.Screen(); screen != "out\r\n" {
		t.Errorf("terminal stdout %q, want %q", screen, "out\r\n")
	}
}
