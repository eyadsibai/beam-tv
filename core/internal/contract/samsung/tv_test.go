//go:build linux || darwin

package samsung

// beam tv <command> and related public commands.

import (
	"os"
	"strings"
	"testing"
)

func TestTVCommands_ATVThatWontListItsApps(t *testing.T) {
	h := newTV(t)
	h.sim.Set(listError)
	h.Beam("tv", "apps").Want(0, table(known), "")
	h.Beam("tv", "apps", "--json").Want(0, toolJSON(false, known), "")
	h.Beam("apps", "--all").Want(2, "", cant("list its apps"))
	h.Beam("apps", "--all", "--json").Want(2, "", cant("list its apps"))
}

func TestTVCommands_AppsWithNoAddress(t *testing.T) {
	// The IDs Beam knows are a guess about a TV that's there: with no address, an error
	h := newTV(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'samsung'\n")
	for _, args := range [][]string{{"tv", "apps"}, {"tv", "apps", "--json"}, {"apps", "--all"}} {
		h.Beam(args...).Want(1, "", "samsungtv: no TV set up yet. Run: rimokon setup\n")
	}
}

func TestTVCommands_AppsAsJSON(t *testing.T) {
	newTV(t).Beam("tv", "apps", "--json").Want(0, toolJSON(true, listed), "")
}

func TestTVCommands_WithASpeakerLinked(t *testing.T) {
	// The TV's own volume, not the speaker's
	h := newTV(t)
	h.speaker()
	louder := strings.Replace(on, "15", "31", 1)
	h.sim.Set(to{"volume": 15, "muted": false})
	h.Beam("tv", "vol").Want(0, "15\n", "")
	h.Beam("tv", "vol", "31").Want(0, "", "")
	h.Beam("tv", "mute").Want(0, "", "")
	if s := h.state(); s.Volume != 31 || !s.Muted {
		t.Errorf("the TV is at %d, muted: %v", s.Volume, s.Muted)
	}
	h.Beam("tv", "unmute").Want(0, "", "")
	if h.state().Muted {
		t.Error("the TV is still muted")
	}
	h.Beam("tv", "status").Want(0, louder, "")
	// and beam status has the speaker's part too, all of it Go's
	h.Beam("status").Want(0, louder+"heos:    volume ?\n", "")
}

func TestTVCommands_EveryNameOfTheKind(t *testing.T) {
	h := newTV(t)
	for _, kind := range []string{"samsung", "samsungtv", "tizen", "Samsung"} {
		h.ConfigTOML("default = 'living'\n[tv.living]\nkind = '" + (kind) + "'\nhost = '" + (h.host) + "'\n")
		h.Beam("tv", "host").Want(0, h.host+"\n", "")
	}
}

func TestTVCommands_StatusInStandbyExits1(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("tv", "status").Want(1, standby, "")
}

func TestTVCommands_Help(t *testing.T) {
	h := newTV(t)
	help := h.Beam("tv", "--help").Out
	if !strings.Contains(help, "On a Samsung Tizen TV") || strings.Contains(help, "samsungtv") {
		t.Errorf("the help is %q", help)
	}
	h.Home.Beam("tv").Want(0, help, "")
	h.Beam("tv", "help").Want(0, help, "")
	h.Beam("tv", "frob").Want(1, "", "samsungtv: unknown command 'frob'; see: rimokon tv --help\n")
}

func TestTVCommands_Host(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "host").Want(0, h.host+"\n", "")
	h.with("SAMSUNGTV_HOST="+nowhere).Beam("tv", "host").Want(0, nowhere+"\n", "")
}

func TestTVCommands_Cast(t *testing.T) {
	newTV(t).Beam("tv", "cast").Want(1, "", "samsungtv: usage: rimokon tv cast <file|dir|url>...   (see: cast --help)\n")
}

func TestTVCommands_FindIsBeamDiscover(t *testing.T) {
	h := newTV(t)
	discover := h.Home.Beam("discover")
	if !strings.Contains(discover.Err, "not searching the network (BEAM_NO_DISCOVERY is set)") {
		t.Errorf("beam discover said %q", discover.Err)
	}
	h.Home.Beam("tv", "find").Want(discover.Code, discover.Out, discover.Err)
	// The old Samsung wrapper passed no arguments to beam discover, even with --json.
	h.Home.Beam("tv", "find", "--json").Want(discover.Code, discover.Out, discover.Err)
}

func TestTVCommands_AScene(t *testing.T) {
	h := newTV(t)
	must(t, os.Mkdir(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/movie", "tv vol 21\nkey up\napp netflix\n", 0o600)
	h.Home.Beam("movie").Want(0, "> rimokon tv vol 21\n> rimokon key up\n> rimokon app netflix\nlaunched Netflix\n", "")
	if v := h.state().Volume; v != 21 {
		t.Errorf("the volume is %d, want 21", v)
	}
	h.wantKeys("KEY_UP")
	h.wantLaunches(overREST("3201907018807"))
}

func TestTVCommands_WaitTV(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("wait-tv", "5").Want(0, "waiting for the TV (up to 5s)...\n", "")
	h.sim.Set(to{"power": "standby"}) // answers, but isn't on
	h.Home.Beam("wait-tv", "1").Want(1, "waiting for the TV (up to 1s)...\n", "beam: TV didn't come up within 1s\n")
}

func TestTVCommands_TheFavouritesAskTheTV(t *testing.T) {
	// beam apps asks the TV for its list (the bash beam had beam tv apps --json do it)
	h := newTV(t)
	r := h.Home.Beam("apps", "--json", "--refresh")
	var said struct {
		Apps []struct {
			Label, ID string
			Available bool
		}
	}
	decode(t, r.Out, &said)
	found := false
	for _, a := range said.Apps {
		found = found || a.Label == "Netflix" && a.ID == "3201907018807" && a.Available
	}
	if r.Code != 0 || !found {
		t.Errorf("exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	h.wantListAsks(1)
}

func TestYouTubeSearchOnTVIsRefused(t *testing.T) {
	newTV(t).Beam("youtube", "search", "--on-tv", "cats").Want(2, "",
		"beam: YouTube search on the TV isn't supported for samsung TVs (LG only); without --on-tv it lists the results here\n")
}

// Developer Mode is an LG TV's.
func TestTVCommands_Devmode(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"devmode"}, {"devmode", "renew"}, {"devmode", "renew", "--quiet"}} {
		h.Home.Beam(args...).Want(1, "", "beam: devmode is for LG webOS TVs only\n")
	}
}
