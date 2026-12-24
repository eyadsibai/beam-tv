package androidemulator

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The only log lines we print from the actual Beam process contain counters,
// timings and readiness. Never print its free-form debug log or editor text.
var imeTraceLine = regexp.MustCompile(`^[0-9T:.+\-]+ beam-core DEBUG \[[0-9]+\] androidtv: IME (observed|ready|deadline) ime=-?[0-9]+ field=-?[0-9]+ focused=(true|false) wait_ms=[0-9]+ age_ms=-?[0-9]+$`)

func imeTrace(log string) []string {
	var lines []string
	for _, line := range strings.Split(log, "\n") {
		if imeTraceLine.MatchString(line) {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestIMETraceContainsOnlyFixedCountersAndTimings(t *testing.T) {
	valid := "2026-12-22T12:37:13.041+0000 beam-core DEBUG [42] androidtv: IME observed ime=1 field=2 focused=true wait_ms=250 age_ms=25"
	log := "another debug message\n" + valid + "\n" + valid + " text=private\n" + strings.Replace(valid, "ime=1", "ime=private", 1) + "\n"
	if got := imeTrace(log); !slices.Equal(got, []string{valid}) {
		t.Fatalf("diagnostic filter returned %+v", got)
	}
}

// Collect just this typing invocation's safe IME trace in the hosted SDK log,
// even when the command exits successfully but the UI check later fails.
func (e *emulator) typeWithIMETrace(t *testing.T, text string) result {
	t.Helper()
	debug := *e
	debug.beamEnv = append(slices.Clone(e.beamEnv), "BEAM_DEBUG=1")
	path := filepath.Join(e.home, "state", "beam", "beam.log")
	before, _ := os.ReadFile(path)
	defer func() {
		after, _ := os.ReadFile(path)
		trace := strings.TrimPrefix(string(after), string(before))
		for _, line := range imeTrace(trace) {
			t.Log(line)
		}
	}()
	return debug.command("type", text)
}
