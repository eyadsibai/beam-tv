//go:build linux || darwin

package config

// Settings that cannot be read: Beam stops each settings-dependent command.

import (
	"os"
	"regexp"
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
		{learnedFile, configFile, "default = 'z'\n[tv.z]\nkind = 'lg'\nhost = '127.0.0.20'\n"},
	} {
		t.Run(c.folder, func(t *testing.T) {
			h := guardedHome(t)
			for _, dir := range []string{"config/beam", "state/beam"} {
				must(t, os.MkdirAll(h.Path(dir), 0o700))
			}
			h.File(c.other, c.text, 0o600)
			must(t, os.MkdirAll(h.Path(c.folder), 0o700))
			withScene(t, h)
			h.Beam("help").WantMatch(0, "(?s)rimokon — .*", "")
			said := "beam: can't read " + h.Path(c.folder) + ": is a directory\n"
			for _, args := range [][]string{{"vol", "5"}, {"night"}, {"tvs"}, {"z", "mcp"}, {"apps"}, {"videos"}, {"youtube", "search", "cats"}, {"cast", "pause"}, {"seek", "10"}, {"gui"}} {
				h.Beam(args...).Want(1, "", said)
			}
			for _, what := range []string{"tvs", "speakers"} {
				h.Beam("--complete", what).Want(1, "", "")
			}
		})
	}
}

// Invalid TOML produces no completion candidates. Valid TOML strings and
// comments do not execute commands when the shell asks for completions.
func TestTabWithAConfigThatIsntPlain(t *testing.T) {
	h := guardedHome(t)
	ran := h.Path("ran")
	settle(t, h, "default = 'den'\n# touch "+ran+"\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.kit]\nkind = 'samsung'\nhost = '127.0.0.21'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.40'\n", nil)
	h.Beam("--complete", "tvs").Want(0, "* den            lg         127.0.0.20\n  kit            samsung    127.0.0.21\n", "")
	h.Beam("--complete", "speakers").Want(0, "  arc            sonos      127.0.0.40\n", "")
	settle(t, h, "touch "+ran+"\n", nil)
	h.Beam("--complete", "tvs").Want(1, "", "")
	h.Beam("--complete", "speakers").Want(1, "", "")
	if _, err := os.Stat(ran); err == nil {
		t.Error("a press of Tab ran the config")
	}
}

// The commands each case is tried with: a TV's, one's own (help) and a scene's.
var anyCommand = [][]string{{"-t", "a", "vol", "5"}, {"night"}}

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
			settle(t, h, nativeTVA, nil)
			h.File(learnedFile, "BEAM_TV=a\n", 0o600)
			withScene(t, h)
			must(t, os.Chmod(h.Path(file), 0))
			t.Cleanup(func() { os.Chmod(h.Path(file), 0o600) })
			h.Beam("help").WantMatch(0, "(?s)rimokon — .*", "")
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
	settle(t, h, "default = 'a'\nenvironment.NOTE = \"\xff\"\n", nil)
	withScene(t, h)
	said := "beam: can't read " + regexp.QuoteMeta(h.Path(configFile)) + `: it isn't UTF-8 text \(byte 0xff on line 2\)` + "\n"
	for _, args := range anyCommand {
		h.Beam(args...).WantMatch(2, "", said)
	}
}

// Historical media/lgtv settings cannot trigger implicit migration.
func TestTheOldLayoutWhateverTheCommand(t *testing.T) {
	h := guardedHome(t)
	for _, dir := range []string{"config/lgtv", "config/media/scenes"} {
		must(t, os.MkdirAll(h.Path(dir), 0o700))
	}
	h.File("config/lgtv/config.json", `{"host": "127.0.0.20"}`, 0o600)
	h.File("config/media/config", "MEDIA_TV=lg\nMEDIA_SONOS=127.0.0.40\n", 0o600)
	h.File("config/media/scenes/night", "-s nosuch vol 5\n", 0o600)
	h.Beam("tvs", "--json").Want(0, "[]\n", "")
	h.Beam("speakers", "--json").Want(0, "[]\n", "")
	h.Beam("help").WantMatch(0, "(?s)rimokon — .*", "")
	for _, name := range []string{configFile, learnedFile, "config/beam/scenes/night"} {
		if _, err := os.Lstat(h.Path(name)); !os.IsNotExist(err) {
			t.Errorf("implicit migration wrote %s: %v", name, err)
		}
	}
}
