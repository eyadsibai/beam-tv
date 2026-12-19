//go:build linux || darwin

package config

// Settings that can't be read, and settings in the layout from before Beam: the Go beam says
// so, or moves them over itself, whatever the command (#352).

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// guardedHome has tripwires for device tools: no command in these tests may reach one.
func guardedHome(t *testing.T) *contract.Home {
	t.Helper()
	h := newSameHome(t)
	for _, tool := range []string{"cast", "dlna", "avahi-resolve", "dns-sd"} {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("device-runs")+`'; exit 99`)
	}
	t.Cleanup(func() {
		if b, _ := os.ReadFile(h.Path("device-runs")); len(b) > 0 {
			t.Errorf("a command ran a device's tool: %q", b)
		}
	})
	return h
}

// A folder where a settings file should be is one Beam can't read: every command stops and
// says so, and none goes to a TV the other file names (#387).
func TestASettingsFileThatIsAFolder(t *testing.T) {
	for _, c := range []struct{ folder, other, text string }{
		{configFile, learnedFile, "BEAM_TV_z=\"lg 127.0.0.20\"\nBEAM_TV=z\n"},
		{learnedFile, configFile, "BEAM_TV_z=\"lg 127.0.0.20\"\nBEAM_TV=z\n"},
	} {
		t.Run(c.folder, func(t *testing.T) {
			h := guardedHome(t)
			for _, dir := range []string{"config/beam", "state/beam"} {
				must(t, os.MkdirAll(h.Path(dir), 0o700))
			}
			h.File(c.other, c.text, 0o600)
			must(t, os.MkdirAll(h.Path(c.folder), 0o700))
			withScene(t, h)
			said := "beam: can't read " + h.Path(c.folder) + ": is a directory\n"
			for _, args := range [][]string{{"vol", "5"}, {"help"}, {"night"}, {"tvs"}, {"z", "mcp"}, {"apps"}, {"videos"}, {"youtube", "search", "cats"}, {"cast", "pause"}, {"seek", "10"}, {"gui"}} {
				h.Beam(args...).Want(1, "", said)
			}
			// Tab's lists are empty, with nothing said
			for _, what := range []string{"tvs", "speakers"} {
				h.Beam("--complete", what).Want(1, "", "")
			}
		})
	}
}

// Tab's lists come from the settings' text, a config that isn't plain values included: it
// lists them, and nothing of it is run (only a file it can't read leaves them empty).
func TestTabWithAConfigThatIsntPlain(t *testing.T) {
	h := guardedHome(t)
	ran := h.Path("ran")
	settle(t, h, `touch "`+ran+`"`+"\nBEAM_TV=den\nBEAM_TV_den=\"lg 127.0.0.20\"\nBEAM_TV_kit=\"samsung 127.0.0.21\"\n"+
		"BEAM_SONOS_arc=127.0.0.40\n", nil)
	h.Beam("--complete", "tvs").Want(0, "* den            lg         127.0.0.20\n  kit            samsung    127.0.0.21\n", "")
	h.Beam("--complete", "speakers").Want(0, "  arc            sonos      127.0.0.40\n", "")
	if _, err := os.Stat(ran); err == nil {
		t.Error("a press of Tab ran the config")
	}
}

// The commands each case is tried with: a TV's, one's own (help) and a scene's.
var anyCommand = [][]string{{"-t", "a", "vol", "5"}, {"help"}, {"night"}}

func withScene(t *testing.T, h *contract.Home) {
	t.Helper()
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/night", "vol 5\n", 0o600)
}

// A settings file Beam may not read stops every command, which reads nothing else and runs
// nothing: beam says which file, as beam tvs does.
func TestASettingsFileItCantRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	for _, file := range []string{configFile, learnedFile} {
		t.Run(file, func(t *testing.T) {
			h := guardedHome(t)
			settle(t, h, `BEAM_TV_a="lg 127.0.0.20"`+"\n", nil)
			h.File(learnedFile, "BEAM_TV=a\n", 0o600)
			withScene(t, h)
			must(t, os.Chmod(h.Path(file), 0))
			t.Cleanup(func() { os.Chmod(h.Path(file), 0o600) })
			said := "beam: can't read " + regexp.QuoteMeta(h.Path(file)) + ": permission denied\n"
			for _, args := range anyCommand {
				h.Beam(args...).WantMatch(1, "", said)
			}
		})
	}
}

// A config that isn't UTF-8 text: which byte, on which line.
func TestAConfigThatIsntText(t *testing.T) {
	h := guardedHome(t)
	settle(t, h, "BEAM_TV=a\nBEAM_TV_a=\"lg 127.0.0.20 room=\xff\"\n", nil)
	withScene(t, h)
	said := "beam: can't read " + regexp.QuoteMeta(h.Path(configFile)) + `: it isn't UTF-8 text \(byte 0xff on line 2\)` + "\n"
	for _, args := range anyCommand {
		h.Beam(args...).WantMatch(2, "", said)
	}
}

// The layout from before Beam (~/.config/media, lgtv, samsungtv) is moved over by whichever
// command comes first, which then goes on with it; once.
func TestTheOldLayoutWhateverTheCommand(t *testing.T) {
	moved := func(h *contract.Home) string {
		return "beam: settings are now in " + h.Path("config/beam") +
			"; the old ~/.config/media, lgtv and samsungtv folders aren't used any more\n"
	}
	old := func(t *testing.T, h *contract.Home) {
		for _, dir := range []string{"config/lgtv", "config/media"} {
			must(t, os.MkdirAll(h.Path(dir), 0o700))
		}
		h.File("config/lgtv/config.json", `{"host": "127.0.0.20"}`, 0o600)
		h.File("config/media/config", "MEDIA_TV=lg\nMEDIA_SONOS=127.0.0.40\n", 0o600)
	}
	t.Run("a TV's command", func(t *testing.T) {
		h := guardedHome(t)
		old(t, h)
		h.Beam("-s", "nosuch", "vol").Want(2, "", moved(h)+"beam: no speaker called 'nosuch' (known: sonos)\n")
		h.Beam("-s", "nosuch", "vol").Want(2, "", "beam: no speaker called 'nosuch' (known: sonos)\n")
	})
	t.Run("help", func(t *testing.T) {
		h := guardedHome(t)
		old(t, h)
		r := h.Beam("help")
		if r.Code != 0 || !strings.HasPrefix(r.Out, "beam — ") || r.Err != moved(h) {
			t.Errorf("exit %d, %.40q, %q", r.Code, r.Out, r.Err)
		}
		h.Beam("tvs").Want(0, "* lg             lg         127.0.0.20       sonos=sonos\n", "")
	})
	t.Run("a scene", func(t *testing.T) {
		h := guardedHome(t)
		old(t, h)
		must(t, os.MkdirAll(h.Path("config/media/scenes"), 0o700))
		h.File("config/media/scenes/night", "-s nosuch vol 5\n", 0o600)
		h.Beam("night").Want(1, "", moved(h)+"beam: "+h.Path("config/beam/scenes/night")+
			":1: no speaker called 'nosuch' (known: sonos); nothing in the scene ran\n")
	})
	// One whose old files can't all be read is moved over as far as it can be, as beam tvs does
	t.Run("a file it can't read", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads any file")
		}
		h := guardedHome(t)
		must(t, os.MkdirAll(h.Path("config/lgtv"), 0o700))
		h.File("config/lgtv/config.json", `{"host": "127.0.0.20"}`, 0)
		r := h.Beam("help")
		if r.Code != 0 || !strings.HasPrefix(r.Out, "beam — ") || r.Err != moved(h) {
			t.Errorf("exit %d, %.40q, %q", r.Code, r.Out, r.Err)
		}
	})
}
