//go:build linux || darwin

package logs

// beam logs --debug-on and --debug-off: log.debug in TOML.

import (
	"fmt"
	"os"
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

// Settings edits must report the conversion boundary even where the logical
// destination can be written. A read-only directory alone would mask writes.
func TestDebug_AnOldConfigNamesMigration(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("read-only=%t", readOnly), func(t *testing.T) {
			if readOnly && os.Geteuid() == 0 {
				t.Skip("root can write a read-only directory")
			}
			h := newHome(t)
			const oldPath = "config/beam/config"
			const old = "# old configuration\n"
			h.File(oldPath, old, 0o444)
			if readOnly {
				dir := h.Path("config/beam")
				must(t, os.Chmod(dir, 0o555))
				t.Cleanup(func() { must(t, os.Chmod(dir, 0o700)) })
			}
			for _, flag := range []string{"--debug-on", "--debug-off"} {
				h.Beam("logs", flag).Want(78, "", "beam: the old settings format is no longer read; run: rimokon settings migrate (or: rimokon settings migrate --print)\n")
				if h.exists(config) || h.read(oldPath) != old {
					t.Fatalf("%s migrated the old file", flag)
				}
			}
		})
	}
}
