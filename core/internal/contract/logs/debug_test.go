//go:build linux || darwin

package logs

// beam logs --debug-on and --debug-off: BEAM_LOG_DEBUG in the config.

import (
	"fmt"
	"testing"
)

func TestDebug_OnAndOffAreKeptInTheConfig(t *testing.T) {
	h := newHome(t)
	h.Config("# mine", "DLNA_PORT=8765")
	where := "(BEAM_LOG_DEBUG in " + h.Path(config) + ")\n"
	h.Beam("logs", "--debug-on").Want(0, "DEBUG lines are now on "+where, "")
	if got := h.read(config); got != "# mine\nDLNA_PORT=8765\nBEAM_LOG_DEBUG=1\n" {
		t.Errorf("the config is %q after --debug-on", got)
	}
	h.Beam("logs", "--debug-off").Want(0, "DEBUG lines are now off "+where, "")
	if got := h.read(config); got != "# mine\nDLNA_PORT=8765\nBEAM_LOG_DEBUG=0\n" {
		t.Errorf("the config is %q after --debug-off", got)
	}
}

func TestDebug_AReadOnlyConfigSaysWhereToSetIt(t *testing.T) {
	h := newHome(t)
	real := h.readOnly("DLNA_PORT=8765\n")
	for _, c := range []struct {
		flag string
		n    int
	}{{"--debug-on", 1}, {"--debug-off", 0}} {
		t.Run(c.flag, func(t *testing.T) {
			h.Beam("logs", c.flag).Want(1, "", fmt.Sprintf("beam: the config is read-only: set BEAM_LOG_DEBUG=%d in "+
				"%s (or where it comes from) yourself\n", c.n, h.Path(config)))
		})
	}
	if got := readFile(t, real); got != "DLNA_PORT=8765\n" {
		t.Errorf("the read-only config is now %q", got)
	}
	if h.exists(learned) {
		t.Error("it wrote the learned file")
	}
}
