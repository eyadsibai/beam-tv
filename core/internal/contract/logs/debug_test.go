//go:build linux || darwin

package logs

// beam logs --debug-on and --debug-off: log.debug in TOML.

import (
	"fmt"
	"testing"
)

func TestDebug_OnAndOffAreKeptInTheConfig(t *testing.T) {
	h := newHome(t)
	h.ConfigTOML("# mine\n[cast]\ndlna_port = 8765\n")
	where := "(log.debug in " + h.Path(config) + ")\n"
	h.Beam("logs", "--debug-on").Want(0, "DEBUG lines are now on "+where, "")
	if got := h.read(config); got != "# mine\n[cast]\ndlna_port = 8765\n[log]\ndebug = true\n" {
		t.Errorf("the config is %q after --debug-on", got)
	}
	h.Beam("logs", "--debug-off").Want(0, "DEBUG lines are now off "+where, "")
	if got := h.read(config); got != "# mine\n[cast]\ndlna_port = 8765\n[log]\ndebug = false\n" {
		t.Errorf("the config is %q after --debug-off", got)
	}
}

func TestDebug_AReadOnlyConfigSaysWhereToSetIt(t *testing.T) {
	h := newHome(t)
	real := h.readOnly("[cast]\ndlna_port = 8765\n")
	for _, c := range []struct {
		flag string
		on   bool
	}{{"--debug-on", true}, {"--debug-off", false}} {
		t.Run(c.flag, func(t *testing.T) {
			h.Beam("logs", c.flag).Want(1, "", fmt.Sprintf("beam: the config is read-only: set log.debug = %t in "+
				"%s (or where it comes from) yourself\n", c.on, h.Path(config)))
		})
	}
	if got := readFile(t, real); got != "[cast]\ndlna_port = 8765\n" {
		t.Errorf("the read-only config is now %q", got)
	}
	if h.exists(learned) {
		t.Error("it wrote the learned file")
	}
}

// Ordinary settings writes create TOML without modifying the retired file.
func TestDebug_IgnoresRetiredConfig(t *testing.T) {
	h := newHome(t)
	const oldPath = "config/beam/config"
	const old = "# old configuration\nBEAM_DEBUG=0\n"
	h.File(oldPath, old, 0o444)
	where := "(log.debug in " + h.Path(config) + ")\n"
	h.Beam("logs", "--debug-on").Want(0, "DEBUG lines are now on "+where, "")
	if got := h.read(config); got != "[log]\ndebug = true\n" {
		t.Errorf("the config is %q after --debug-on", got)
	}
	h.Beam("logs", "--debug-off").Want(0, "DEBUG lines are now off "+where, "")
	if got := h.read(config); got != "[log]\ndebug = false\n" {
		t.Errorf("the config is %q after --debug-off", got)
	}
	if h.read(oldPath) != old {
		t.Fatal("the old config changed")
	}
}
