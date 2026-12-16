//go:build linux || darwin

package settings

import (
	"os"
	"path/filepath"

	"testing"
	"time"
)

// ~/.config/media, lgtv and samsungtv, from before Beam: copied over once, by the first
// command that reads the settings.

// old writes a file of the layout before Beam, under config/.
func (h *home) old(path, text string) string {
	h.t.Helper()
	name := filepath.Join("config", path)
	h.mkdir(filepath.Dir(name), 0o700)
	h.File(name, text, 0o600)
	return name
}

func (h *home) movedSaid() string {
	return "beam: settings are now in " + h.Path("config/beam") +
		"; the old ~/.config/media, lgtv and samsungtv folders aren't used any more\n"
}

// fresh is a home with no config of its own yet.
func fresh(t *testing.T) *home {
	t.Helper()
	h := newHome(t)
	h.remove(configFile)
	return h
}

func TestOldLayout_TheFirstCommandBringsItOverOnce(t *testing.T) {
	h := fresh(t)
	h.old("media/config", "# living room\nMEDIA_TV=lg\nMEDIA_SONOS=127.0.0.40\nTV_SCREEN_SCALE=1\n")
	h.old("media/scenes/movie", "tv on\n")
	h.old("lgtv/config.json", `{"host": "127.0.0.20", "mac": "aa:bb:cc:dd:ee:ff"}`)
	key := h.old("lgtv/client-key", "KEY")
	listed := "* lg             lg         127.0.0.20       mac=aa:bb:cc:dd:ee:ff  sonos=sonos\n"
	h.Beam("tvs").Want(0, listed, h.movedSaid())
	h.Beam("tvs").Want(0, listed, "") // once, and said once
	h.Beam("speakers", "--json").Want(0, `[{"name": "sonos", "kind": "sonos", "host": "127.0.0.40"}]`+"\n", "")
	h.wantConf("# living room\nTV_SCREEN_SCALE=1\nBEAM_TV=lg\nBEAM_TV_lg='lg 127.0.0.20 mac=aa:bb:cc:dd:ee:ff sonos=sonos'\n" +
		"BEAM_SONOS_sonos=127.0.0.40\n")
	if got, m := h.read(keys+"/lg.lg-client-key"), h.mode(keys+"/lg.lg-client-key"); got != "KEY" || m != 0o600 {
		t.Errorf("the key is %q, mode %o", got, m)
	}
	if got := h.read("config/beam/scenes/movie"); got != "tv on\n" {
		t.Errorf("the scene is %q", got)
	}
	if got := h.read(key); got != "KEY" { // copied, not moved
		t.Errorf("the old key is %q", got)
	}
}

func TestOldLayout_AConfigAlreadyThereIsOnlyFilledIn(t *testing.T) {
	h := newHome(t)
	h.old("media/config", "MEDIA_SONOS=127.0.0.40\nMEDIA_VIDEO_DIRS=/videos\n")
	h.old("media/scenes/movie", "tv on\n")
	h.old("lgtv/config.json", `{"host": "127.0.0.99"}`)
	h.old("lgtv/client-key", "KEY")
	h.old("beam/scenes/mine", "tv off\n")
	h.write(`BEAM_TV_den="lg 127.0.0.20"`+"\n", nil)
	h.Beam("tvs").WantMatch(0, `\* den            lg         127\.0\.0\.20\n`, `beam: settings are now in .*\n`)
	h.wantConf(`BEAM_TV_den="lg 127.0.0.20"` + "\n")
	if got := h.read(keys + "/den.lg-client-key"); got != "KEY" { // its TV is den now
		t.Errorf("den's key is %q", got)
	}
	if got := h.read(learnedFile); got != "BEAM_SONOS_sonos=127.0.0.40\nBEAM_VIDEO_DIRS=/videos\n" {
		t.Errorf("learned %q", got)
	}
	entries, err := os.ReadDir(h.Path("config/beam/scenes"))
	must(t, err)
	if len(entries) != 1 || entries[0].Name() != "mine" { // none brought over
		t.Errorf("the scenes are %v", entries)
	}
}

func TestOldLayout_ASpeakerAndFoldersAlreadySetUpStay(t *testing.T) {
	h := newHome(t)
	h.old("media/config", "MEDIA_SONOS=127.0.0.40\nMEDIA_VIDEO_DIRS=/videos\n")
	text := `BEAM_TV_den="lg 127.0.0.20 sonos=arc"` + "\nBEAM_SONOS_arc=127.0.0.40\nBEAM_VIDEO_DIRS=/films\n"
	h.write(text, nil)
	h.Beam("speakers").Want(0, "  arc            sonos      127.0.0.40\n", h.movedSaid()) // not twice
	h.wantConf(text)
	if h.exists(learnedFile) {
		t.Error("something was learned")
	}
}

func TestOldLayout_TheKeysComeAsTheyAre(t *testing.T) {
	h := fresh(t)
	h.old("media/config", "MEDIA_VIDEO_DIRS='/videos:/mnt/my films'\n")
	h.old("lgtv/config.json", `{"host": "127.0.0.20"}`)
	h.old("lgtv/devmode-token", "TOK\n")
	monthAgo := time.Now().Add(-30 * 24 * time.Hour).Truncate(time.Second) // when the TV last took it: copying isn't taking
	must(t, os.Chtimes(h.Path(h.old("lgtv/client-key", "KEY")), monthAgo, monthAgo))
	h.mkdir("config/media/scenes", 0o700)
	dotfiles := h.Path("dotfiles/movie") // a link stays one
	must(t, os.Symlink(dotfiles, h.Path("config/media/scenes/movie")))
	must(t, os.Remove(h.Path("config/beam")))
	h.Beam("tvs").Want(0, "* lg             lg         127.0.0.20\n", h.movedSaid())
	h.wantConf("BEAM_TV=lg\nBEAM_TV_lg='lg 127.0.0.20'\nBEAM_VIDEO_DIRS='/videos:/mnt/my films'\n")
	if m := h.mode("config/beam"); m != 0o700 {
		t.Errorf("config/beam's mode is %o", m)
	}
	if got, m := h.read(keys+"/lg.lg-devmode-token"), h.mode(keys+"/lg.lg-devmode-token"); got != "TOK\n" || m != 0o600 {
		t.Errorf("the token is %q, mode %o", got, m)
	}
	fi, err := os.Stat(h.Path(keys + "/lg.lg-client-key"))
	must(t, err)
	if !fi.ModTime().Equal(monthAgo) {
		t.Errorf("the key's time is %v, want %v", fi.ModTime(), monthAgo)
	}
	if got, err := os.Readlink(h.Path("config/beam/scenes/movie")); err != nil || got != dotfiles {
		t.Errorf("the scene's link is %q, %v", got, err)
	}
}

func TestOldLayout_ASamsungTVAndItsToken(t *testing.T) {
	h := fresh(t)
	h.old("media/config", "MEDIA_TV=samsung\n")
	h.old("samsungtv/config.json", `{"host": "127.0.0.21", "mac": "aa:bb:cc:dd:ee:ff"}`)
	h.old("samsungtv/token", "TOKEN")
	h.old("lgtv/config.json", `{"host": "127.0.0.20"}`) // an LG TV from before it
	h.old("lgtv/client-key", "KEY")
	h.Beam("tvs").Want(0, "* samsung        samsung    127.0.0.21       mac=aa:bb:cc:dd:ee:ff\n", h.movedSaid())
	h.wantKeys("samsung.samsung-token")
	if got, m := h.read(keys+"/samsung.samsung-token"), h.mode(keys+"/samsung.samsung-token"); got != "TOKEN" || m != 0o600 {
		t.Errorf("the token is %q, mode %o", got, m)
	}
}

func TestOldLayout_ADLNATV(t *testing.T) {
	h := fresh(t)
	h.old("media/config", "MEDIA_TV=dlna\nCAST_HOST=127.0.0.50\n")
	h.Beam("tvs").Want(0, "* tv             dlna       127.0.0.50\n", h.movedSaid())
	h.wantConf("BEAM_TV=tv\nBEAM_TV_tv='dlna 127.0.0.50'\n")
}

func TestOldLayout_AManagedConfigIsLeftAndKeepsWorking(t *testing.T) {
	// home-manager's: a link to a file nobody can write. What it says is learned instead
	if os.Geteuid() == 0 {
		t.Skip("root can write a read-only file")
	}
	h := fresh(t)
	text := "MEDIA_SONOS=127.0.0.40\nTV_SCREEN_SCALE=1\n"
	h.File("managed", text, 0o444)
	h.mkdir("config/media", 0o700)
	must(t, os.Symlink(h.Path("managed"), h.Path("config/media/config")))
	h.old("lgtv/config.json", `{"host": "127.0.0.20"}`)
	h.Beam("tvs").Want(0, "* lg             lg         127.0.0.20       sonos=sonos\n",
		"beam: "+h.Path("config/media/config")+" is managed by another tool; move it to "+h.Path(configFile)+" there\n"+
			"      (see `beam tvs` and "+h.Path(learnedFile)+" for the new lines)\n"+h.movedSaid())
	if got := h.read(learnedFile); got != "BEAM_TV=lg\nBEAM_TV_lg='lg 127.0.0.20 sonos=sonos'\nBEAM_SONOS_sonos=127.0.0.40\nTV_SCREEN_SCALE=1\n" {
		t.Errorf("learned %q", got)
	}
	if h.exists(configFile) {
		t.Error("a config was made")
	}
	if got := h.read("managed"); got != text {
		t.Errorf("the managed file is %q", got)
	}
}
