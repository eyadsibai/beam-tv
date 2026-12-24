//go:build linux || darwin

package lg

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	lgsim "github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

const (
	baseHomeApp = "com.webos.app.home"
	baseBrowser = "com.webos.app.browser"
	baseYouTube = "youtube.leanback.v4"
	baseApps    = "Netflix                      netflix\n" +
		"Plex                         cdp-30\n" +
		"Prime Video                  amazon\n" +
		"Web Browser                  " + baseBrowser + "\n" +
		"YouTube                      " + baseYouTube + "\n"
	baseAppsJSON = `[{"id": "netflix", "name": "Netflix"}, {"id": "cdp-30", "name": "Plex"}, ` +
		`{"id": "amazon", "name": "Prime Video"}, {"id": "` + baseBrowser + `", "name": "Web Browser"}, ` +
		`{"id": "` + baseYouTube + `", "name": "YouTube"}]` + "\n"
)

func (h *home) baseWantApp(want string) {
	h.t.Helper()
	if got := h.state().App; got != want {
		h.t.Errorf("app %q, want %q", got, want)
	}
}

func (h *home) baseWantLaunches(want ...lgsim.Launch) {
	h.t.Helper()
	got := h.state().Launches
	if len(got) != len(want) || (len(want) != 0 && !reflect.DeepEqual(got, want)) {
		h.t.Errorf("launches %+v, want %+v", got, want)
	}
}

func TestLGApps_ListsApps(t *testing.T) {
	h := newTV(t)
	for _, cmd := range []string{"apps", "app"} {
		h.Beam("tv", cmd).Want(0, baseApps, "")
	}
	h.Beam("tv", "apps", "--json").Want(0, baseAppsJSON, "")
}

func TestLGApps_LaunchByNameOrID(t *testing.T) {
	h := newTV(t)
	for _, c := range []struct{ query, id, label string }{
		{"netflix", "netflix", "Netflix"}, {"NETFLIX", "netflix", "Netflix"}, {"prime", "amazon", "Prime Video"},
		{"you", baseYouTube, "YouTube"}, {"cdp-30", "cdp-30", "Plex"}, {"web browser", baseBrowser, "Web Browser"},
		{"com.webos.app.hdmi1", "com.webos.app.hdmi1", "HDMI 1"}, {liveTV, liveTV, "Live TV"},
	} {
		h.Beam(append([]string{"tv", "app"}, strings.Fields(c.query)...)...).Want(0, "launched "+c.label+"\n", "")
		h.baseWantApp(c.id)
	}
}

func TestLGApps_LaunchParams(t *testing.T) {
	h := newTV(t)
	const bad = "lgtv: --params needs a JSON object, e.g. --params '{\"key\": 1}'\n"
	h.Beam("tv", "app", "netflix", "--params", "{nope").Want(1, "", bad)
	h.Beam("tv", "app", "netflix", "--params").Want(1, "", bad)
	h.Beam("tv", "app", "--params", "{}").Want(1, "", "lgtv: usage: rimokon tv app <name|id> [--params JSON]\n")
	h.baseWantLaunches()
	h.Beam("tv", "app", "netflix", "--params", `{"contentTarget": "x"}`).Want(0, "launched Netflix\n", "")
	h.baseWantLaunches(lgsim.Launch{ID: "netflix", Params: map[string]any{"contentTarget": "x"}})
}

func TestLGApps_UnknownApps(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "app", "home").Want(1, "", "lgtv: no app matching 'home'; see: rimokon tv apps\n")
	h.Beam("tv", "app", "no", "such", "app").Want(1, "", "lgtv: no app matching 'no such app'; see: rimokon tv apps\n")
	h.Beam("tv", "close", "nothing").Want(1, "", "lgtv: no app matching 'nothing'; see: rimokon tv apps\n")
	h.Beam("tv", "app", "com.example.gone").Want(1, "", "lgtv: app failed: \"com.example.gone\" was not found OR Unsupported Application Type\n")
	h.baseWantLaunches()
}

func TestLGApps_Foreground(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "foreground").Want(0, liveTV+"\n", "")
	h.sim.Set(to{"app": "netflix"})
	h.Beam("tv", "foreground").Want(0, "netflix\n", "")
}

func TestLGApps_CloseReopensWhatWasOn(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "app", "netflix").Want(0, "launched Netflix\n", "")
	h.Beam("tv", "close", "netflix").Want(0, "closed Netflix\nback to Live TV\n", "")
	h.baseWantApp(liveTV)
	h.baseWantLaunches(lgsim.Launch{ID: "netflix"}, lgsim.Launch{ID: liveTV})
}

func TestLGApps_CloseReopensAnInput(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "input", "2").Want(0, "switched to HDMI_2 (PC)\n", "")
	h.Beam("tv", "app", "plex").Want(0, "launched Plex\n", "")
	h.Beam("tv", "close", "plex").Want(0, "closed Plex\nback to HDMI 2\n", "")
	h.baseWantApp("com.webos.app.hdmi2")
}

func TestLGApps_CloseGoesBackThroughAChain(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "app", "netflix").Want(0, "launched Netflix\n", "")
	h.Beam("tv", "app", "plex").Want(0, "launched Plex\n", "")
	h.Beam("tv", "close", "netflix").Want(0, "closed Netflix\n", "")
	h.baseWantApp("cdp-30")
	h.Beam("tv", "close", "plex").Want(0, "closed Plex\nback to Live TV\n", "")
}

func TestLGApps_CloseHome(t *testing.T) {
	t.Run("before the app", func(t *testing.T) {
		h := newTV(t)
		h.Beam("tv", "app", "netflix").Want(0, "launched Netflix\n", "")
		h.Beam("tv", "close", "--home", "netflix").Want(0, "closed Netflix\n", "")
		h.baseWantApp(baseHomeApp)
	})
	t.Run("after the app", func(t *testing.T) {
		h := newTV(t)
		h.Beam("tv", "app", "plex").Want(0, "launched Plex\n", "")
		h.Beam("tv", "close", "plex", "--home").Want(0, "closed Plex\n", "")
		h.baseWantApp(baseHomeApp)
	})
}

func TestLGApps_CloseWithNoPreviousApp(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"app": "netflix"})
	h.Beam("tv", "close", "netflix").Want(0, "closed Netflix\n", "")
	h.baseWantApp(baseHomeApp)
	h.baseWantLaunches()
}

func TestLGApps_CloseBackgroundApp(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "close", "plex").Want(0, "closed Plex\n", "")
	h.baseWantApp(liveTV)
}

func TestLGApps_CloseWhenReopeningFails(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "app", "netflix").Want(0, "launched Netflix\n", "")
	h.sim.Set(to{"errors": to{"ssap://system.launcher/launch": "500 Application error"}})
	h.Beam("tv", "close", "netflix").Want(0, "closed Netflix\n",
		"lgtv: couldn't go back to Live TV (500 Application error); the TV stays where it went\n")
	h.baseWantApp(baseHomeApp)
}

func TestLGApps_ExpiredPreviousApp(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "app", "netflix").Want(0, "launched Netflix\n", "")
	const note = "state/beam/lg-previous.json"
	var notes map[string]map[string]struct {
		Prev string  `json:"prev"`
		At   float64 `json:"at"`
	}
	must(t, json.Unmarshal([]byte(h.read(note)), &notes))
	entry := notes["living"]["netflix"]
	if entry.Prev != liveTV {
		t.Fatalf("previous app %q, want %q", entry.Prev, liveTV)
	}
	info, err := os.Stat(h.Path(note))
	must(t, err)
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("previous app file permissions %o, want 0600", mode)
	}
	entry.At -= (12*time.Hour + time.Minute).Seconds()
	notes["living"]["netflix"] = entry
	b, err := json.Marshal(notes)
	must(t, err)
	h.File(note, string(b), 0o600)
	h.Beam("tv", "close", "netflix").Want(0, "closed Netflix\n", "")
	h.baseWantApp(baseHomeApp)
}

func TestLGApps_CloseNeedsAnApp(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"tv", "close"}, {"tv", "close", "--home"}} {
		h.Beam(args...).Want(1, "", "lgtv: usage: rimokon tv close [--home] <name|id>\n")
	}
}
