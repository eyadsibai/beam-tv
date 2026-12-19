package contract

import (
	"fmt"
	"strings"
	"testing"
)

// macOS registers each process group and must forget it once its leader is reaped.
func TestProcessStopForgetsGroup(t *testing.T) {
	pid, messages := stopWithWatchdogMessages(t)
	lines := strings.Split(strings.TrimSuffix(messages, "\n"), "\n")
	start := fmt.Sprintf("+ %d ", pid)
	stop := fmt.Sprintf("- %d", pid)
	if len(lines) != 2 || !strings.HasPrefix(lines[0], start) || len(lines[0]) <= len(start) || lines[1] != stop {
		t.Errorf("watchdog messages %q, want %q with start time then %q", lines, start, stop)
	}
}
