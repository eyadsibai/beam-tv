//go:build linux || darwin

package logs

import (
	"fmt"
	"strings"
	"testing"
)

// Exercise the cross-process writer's deduplication and level boundary together.
func TestWrite_DifferentLevelsAndDurations(t *testing.T) {
	h := newHome(t)
	for i := range 5 {
		h.Beam("log", "plugin", "WARN", fmt.Sprintf("beam cast watch: exit 1 in 0.0%ds: no service", i)).Want(0, "", "")
	}
	h.Beam("log", "plugin", "WARN", "something else").Want(0, "", "")
	h.Beam("log", "plugin", "ERROR", "something else").Want(0, "", "")
	got := strings.Split(strings.TrimSuffix(h.read(log), "\n"), "\n")
	if len(got) != 3 {
		t.Fatalf("%d lines, want 3", len(got))
	}
	_, rest, _ := strings.Cut(got[2], " ")
	got[2] = "2000-01-01T00:00:00.000+0000 " + rest
	h.File(log, strings.Join(got, "\n")+"\n", 0o600)
	h.Beam("log", "plugin", "ERROR", "something else").Want(0, "", "")
	if got := len(h.written()); got != 4 {
		t.Errorf("%d lines after repeat outside the minute, want 4", got)
	}
}

func TestWrite_RotatedLogRemainsPrivate(t *testing.T) {
	h := newHome(t)
	h.put([]string{strings.Repeat("x", 5000)})
	h.with("BEAM_LOG_MAX=4000").Run("bash", "-c", "umask 022; rimokon log plugin WARN after").Want(0, "", "")
	if mode := h.mode(log); mode != 0o600 {
		t.Errorf("rotated log mode %o, want 600", mode)
	}
	h.wantWritten("plugin WARN after")
}
