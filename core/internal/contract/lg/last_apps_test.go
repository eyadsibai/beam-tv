//go:build linux || darwin

package lg

// The remaining beam app/close/input/key/notify contracts. The older base suite
// checks the TV-specific verb forms; these exercise the public Beam aliases.
import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	lgsim "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

const (
	lastInputs      = "HDMI_1       Game Console\nHDMI_2       PC\nHDMI_3       HDMI 3   (nothing connected)\nHDMI_4       HDMI 4   (nothing connected)\n"
	lastKeyUsage    = "lgtv: usage: rimokon tv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|EXIT|MENU|INFO|VOLUMEUP|... (several allowed)\n"
	lastAppsAllJSON = `[
  {
    "id": "netflix",
    "title": "Netflix"
  },
  {
    "id": "cdp-30",
    "title": "Plex"
  },
  {
    "id": "amazon",
    "title": "Prime Video"
  },
  {
    "id": "com.webos.app.browser",
    "title": "Web Browser"
  },
  {
    "id": "youtube.leanback.v4",
    "title": "YouTube"
  }
]` + "\n"
)

func TestLGPublicApps_ListAndLaunch(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("app").Want(0, baseApps, "")
	for _, c := range []struct{ query, id, title string }{
		{"netflix", "netflix", "Netflix"}, {"NETFLIX", "netflix", "Netflix"}, {"prime", "amazon", "Prime Video"},
		{"you", baseYouTube, "YouTube"}, {"cdp-30", "cdp-30", "Plex"}, {"web browser", baseBrowser, "Web Browser"},
		{"com.webos.app.hdmi1", "com.webos.app.hdmi1", "HDMI 1"}, {liveTV, liveTV, "Live TV"},
	} {
		h.Home.Beam(append([]string{"app"}, strings.Fields(c.query)...)...).Want(0, "launched "+c.title+"\n", "")
		h.baseWantApp(c.id)
	}
}

func TestLGPublicApps_ParamsAndUsage(t *testing.T) {
	h := newTV(t)
	const bad = "lgtv: --params needs a JSON object, e.g. --params '{\"key\": 1}'\n"
	h.Home.Beam("app", "netflix", "--params", "{nope").Want(1, "", bad)
	h.Home.Beam("app", "netflix", "--params").Want(1, "", bad)
	h.Home.Beam("app", "--params", "{}").Want(1, "", "lgtv: usage: rimokon tv app <name|id> [--params JSON]\n")
	h.baseWantLaunches()
	h.Home.Beam("app", "netflix", "--params", `{"contentTarget": "x", "n": 1.0}`).Want(0, "launched Netflix\n", "")
	first := lgsim.Launch{ID: "netflix", Params: map[string]any{"contentTarget": "x", "n": float64(1)}}
	h.baseWantLaunches(first)
	h.Home.Beam("app", "plex", "--params", "{}").Want(0, "launched Plex\n", "")
	h.baseWantLaunches(first, lgsim.Launch{ID: "cdp-30"})
}

func TestLGPublicApps_UnknownAndRefused(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("app", "home").Want(1, "", "lgtv: no app matching 'home'; see: rimokon tv apps\n")
	h.Home.Beam("app", "no", "such", "app").Want(1, "", "lgtv: no app matching 'no such app'; see: rimokon tv apps\n")
	h.Home.Beam("app", " ").Want(1, "", "lgtv: no app named; see: rimokon tv apps\n")
	h.Home.Beam("close", "nothing").Want(1, "", "lgtv: no app matching 'nothing'; see: rimokon tv apps\n")
	h.Home.Beam("app", "com.example.gone").Want(1, "", "lgtv: app failed: \"com.example.gone\" was not found OR Unsupported Application Type\n")
	h.baseWantLaunches()
	h.sim.Set(to{"errors": to{"ssap://com.webos.applicationManager/listLaunchPoints": "401 insufficient permissions"}})
	for _, args := range [][]string{{"app"}, {"app", "netflix"}, {"close", "netflix"}} {
		h.Home.Beam(args...).Want(1, "", "lgtv: "+args[0]+" failed: 401 insufficient permissions\n")
	}
}

func TestLGPublicApps_UnansweredLaunch(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"unanswered": []string{"ssap://system.launcher/launch"}})
	h.Home.Beam("app", "netflix").Want(1, "", "lgtv: app failed: the TV didn't answer\n")
}

func TestLGPublicApps_AllAndFavourites(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("apps", "--all").Want(0, baseApps, "")
	h.Home.Beam("apps", "--all", "--json").Want(0, lastAppsAllJSON, "")
	h.Home.Beam("apps", "--json", "--all").Want(0, lastAppsAllJSON, "")
	h.Home.Beam("tv", "apps", "--json").Want(0, baseAppsJSON, "")
	p := h.Home.Beam("apps", "--json")
	if p.Code != 0 || p.Err != "" {
		t.Fatalf("favourites: exit %d, stderr %q", p.Code, p.Err)
	}
	var got struct {
		TV, Kind string
		Apps     []struct{ Label string }
	}
	must(t, json.Unmarshal([]byte(p.Out), &got))
	var labels []string
	for _, a := range got.Apps {
		labels = append(labels, a.Label)
	}
	if got.TV != "living" || got.Kind != "lg" || !slices.Equal(labels, []string{"Netflix", "YouTube", "Prime Video", "Plex"}) {
		t.Errorf("favourites: %+v", got)
	}
}

func TestLGPublicApps_AllRefusedOrOff(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"errors": to{"ssap://com.webos.applicationManager/listLaunchPoints": "401 insufficient permissions"}})
	for _, args := range [][]string{{"apps", "--all"}, {"apps", "--all", "--json"}} {
		h.Home.Beam(args...).Want(1, "", "lgtv: apps failed: 401 insufficient permissions\n")
	}
	h.sim.Set(to{"errors": to{}, "power": "off"})
	for _, args := range [][]string{{"apps", "--all"}, {"apps", "--all", "--json"}} {
		h.Home.Beam(args...).WantMatch(1, "", unreachable(h.host))
	}
}

func TestLGPublicApps_AllOfAnUnsupportedTV(t *testing.T) {
	h := newTV(t)
	h.tvs("living", tvSettings("living", "lg", h.host), tvSettings("box", "dlna", "127.0.0.9"), tvSettings("cc", "chromecast", "127.0.0.9"), tvSettings("desk", "cec", "auto"))
	for _, c := range []struct{ name, kind string }{{"box", "dlna"}, {"cc", "chromecast"}, {"desk", "cec"}} {
		h.Home.Beam(c.name, "apps", "--all").Want(2, "", "beam: the "+c.name+" ("+c.kind+") can't list its apps\n")
	}
}

func TestLGPublicClose_ReturnAndForget(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
	h.Home.Beam("close", "netflix").Want(0, "closed Netflix\nback to Live TV\n", "")
	h.baseWantApp(liveTV)
	h.baseWantLaunches(lgsim.Launch{ID: "netflix"}, lgsim.Launch{ID: liveTV})
	var notes map[string]any
	must(t, json.Unmarshal([]byte(h.read("state/beam/lg-previous.json")), &notes))
	if len(notes) != 0 {
		t.Errorf("returning was noted: %v", notes)
	}
	h.Home.Beam("input", "2").Want(0, "switched to HDMI_2 (PC)\n", "")
	h.Home.Beam("app", "plex").Want(0, "launched Plex\n", "")
	h.Home.Beam("close", "plex").Want(0, "closed Plex\nback to HDMI 2\n", "")
	h.baseWantApp("com.webos.app.hdmi2")
}

func TestLGPublicClose_Chain(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
	h.Home.Beam("app", "plex").Want(0, "launched Plex\n", "")
	h.Home.Beam("close", "netflix").Want(0, "closed Netflix\n", "")
	h.baseWantApp("cdp-30")
	h.Home.Beam("close", "plex").Want(0, "closed Plex\nback to Live TV\n", "")
}

func TestLGPublicClose_Home(t *testing.T) {
	t.Run("explicit", func(t *testing.T) {
		h := newTV(t)
		h.Home.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
		h.Home.Beam("close", "--home", "netflix").Want(0, "closed Netflix\n", "")
		h.baseWantApp(baseHomeApp)
		h.Home.Beam("app", "plex").Want(0, "launched Plex\n", "")
		h.Home.Beam("close", "plex", "--home").Want(0, "closed Plex\n", "")
		h.baseWantApp(baseHomeApp)
	})
	t.Run("remote-launched", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"app": "netflix"})
		h.Home.Beam("close", "netflix").Want(0, "closed Netflix\n", "")
		h.baseWantApp(baseHomeApp)
		h.baseWantLaunches()
	})
	t.Run("opened from home", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"app": baseHomeApp})
		h.Home.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
		h.Home.Beam("close", "netflix").Want(0, "closed Netflix\n", "")
		h.baseWantLaunches(lgsim.Launch{ID: "netflix"})
	})
	t.Run("background", func(t *testing.T) {
		h := newTV(t)
		h.Home.Beam("close", "plex").Want(0, "closed Plex\n", "")
		h.baseWantApp(liveTV)
	})
}

func TestLGPublicClose_ReopeningFails(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		settings     to
	}{
		{"refused", "500 Application error", to{"errors": to{"ssap://system.launcher/launch": "500 Application error"}}},
		{"unanswered", "TimeoutError", to{"unanswered": []string{"ssap://system.launcher/launch"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newTV(t)
			h.Home.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
			h.sim.Set(c.settings)
			h.Home.Beam("close", "netflix").Want(0, "closed Netflix\n", "lgtv: couldn't go back to Live TV ("+c.reason+"); the TV stays where it went\n")
			h.baseWantApp(baseHomeApp)
		})
	}
}

func TestLGPublicClose_RefusedAndUsage(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"close"}, {"close", "--home"}} {
		h.Home.Beam(args...).Want(1, "", "lgtv: usage: rimokon tv close [--home] <name|id>\n")
	}
	h.Home.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
	h.sim.Set(to{"errors": to{"ssap://system.launcher/close": "401 insufficient permissions"}})
	h.Home.Beam("close", "netflix").Want(1, "", "lgtv: close failed: 401 insufficient permissions\n")
	h.baseWantApp("netflix")
	h.sim.Set(to{"errors": to{"ssap://system.launcher/close": "403 access denied"}})
	h.Home.Beam("close", "netflix").Want(1, "", baseDialCloseError)
	h.baseWantDIALLog()
}

func TestLGPublicClose_DIAL(t *testing.T) {
	t.Run("stops", func(t *testing.T) {
		h := newTV(t)
		h.Home.Beam("app", "youtube").Want(0, "launched YouTube\n", "")
		if code, _ := h.baseDIAL(http.MethodPost); code != 201 {
			t.Fatalf("DIAL POST=%d", code)
		}
		h.Home.Beam("close", "youtube").Want(0, "closed YouTube\nback to Live TV\n", "")
		h.baseWantApp(liveTV)
		h.baseWantDIALLog("POST", "DELETE")
		h.baseWantYouTubeRunning(false)
	})
	t.Run("cannot stop", func(t *testing.T) {
		h := newTV(t)
		h.Home.Beam("app", "youtube").Want(0, "launched YouTube\n", "")
		if code, _ := h.baseDIAL(http.MethodPost); code != 201 {
			t.Fatalf("DIAL POST=%d", code)
		}
		for _, knob := range []to{{"dial_errors": 5}, {"dial_garbled": 1}} {
			h.sim.Set(knob)
			h.Home.Beam("close", "youtube").Want(1, "", baseDialCloseError)
			h.sim.Set(to{"dial_errors": 0, "dial_garbled": 0})
		}
		h.baseWantYouTubeRunning(true)
	})
}

func TestLGPublicClose_ExpiredNote(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
	const file = "state/beam/lg-previous.json"
	var notes map[string]map[string]struct {
		Prev string  `json:"prev"`
		At   float64 `json:"at"`
	}
	must(t, json.Unmarshal([]byte(h.read(file)), &notes))
	n := notes["living"]["netflix"]
	if n.Prev != liveTV {
		t.Fatalf("previous app = %q", n.Prev)
	}
	info, err := os.Stat(h.Path(file))
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("previous app file mode = %o", info.Mode().Perm())
	}
	n.At -= (12*time.Hour + time.Minute).Seconds()
	notes["living"]["netflix"] = n
	b, err := json.Marshal(notes)
	must(t, err)
	h.File(file, string(b), 0o600)
	h.Home.Beam("close", "netflix").Want(0, "closed Netflix\n", "")
	h.baseWantApp(baseHomeApp)
}

func TestLGPublicInputs(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("input").Want(0, lastInputs, "")
	for _, arg := range []string{"9", "dvd"} {
		h.Home.Beam("input", arg).Want(1, "", "lgtv: no input matching '"+arg+"'; see: rimokon tv input\n")
	}
	h.baseWantApp(liveTV)
	for _, c := range []struct{ arg, number, title string }{{"2", "2", "PC"}, {"hdmi_1", "1", "Game Console"}, {"game", "1", "Game Console"}, {"pc", "2", "PC"}, {"4", "4", "HDMI 4"}} {
		h.Home.Beam("input", c.arg).Want(0, "switched to HDMI_"+c.number+" ("+c.title+")\n", "")
		h.baseWantApp("com.webos.app.hdmi" + c.number)
	}
	h.sim.Set(to{"errors": to{"ssap://tv/getExternalInputList": "401 insufficient permissions"}})
	h.Home.Beam("input").Want(1, "", "lgtv: input failed: 401 insufficient permissions\n")
	h.sim.Set(to{"errors": to{"ssap://tv/switchInput": "500 Application error"}})
	h.Home.Beam("input", "2").Want(1, "", "lgtv: input failed: 500 Application error\n")
}

func TestLGPublicKeysAndNotify(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("key", "up", "DOWN", "Enter", "back").Want(0, "", "")
	if got := h.state().Keys; !slices.Equal(got, []string{"UP", "DOWN", "ENTER", "BACK"}) {
		t.Errorf("keys = %q", got)
	}
	h.Home.Beam("key", "volumeup", "home").Want(0, "", "")
	if s := h.state(); s.Volume != 13 || s.App != baseHomeApp {
		t.Errorf("volume = %d, app = %q", s.Volume, s.App)
	}
	h.Home.Beam("key").Want(1, "", lastKeyUsage)
	h.sim.Set(to{"errors": to{"ssap://com.webos.service.networkinput/getPointerInputSocket": "401 insufficient permissions"}})
	h.Home.Beam("key", "up").Want(1, "", "lgtv: key failed: 401 insufficient permissions\n")
	h.sim.Set(to{"errors": to{}})
	h.Home.Beam("notify").Want(1, "", notifyUsage)
	if got := h.state().Toasts; len(got) != 0 {
		t.Errorf("toasts = %q", got)
	}
	h.Home.Beam("notify", "dinner", "is", "ready").Want(0, "", "")
	h.Home.Beam("notify", "ünïcode ✓").Want(0, "", "")
	if got := h.state().Toasts; !slices.Equal(got, []string{"dinner is ready", "ünïcode ✓"}) {
		t.Errorf("toasts = %q", got)
	}
	h.sim.Set(to{"errors": to{"ssap://system.notifications/createToast": "401 insufficient permissions"}})
	h.Home.Beam("notify", "hi").Want(1, "", "lgtv: notify failed: the TV refused the notification\n")
}

func TestLGPublicApps_ScreenOffAndTVOff(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "Screen Off"})
	h.Home.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
	h.Home.Beam("key", "up").Want(0, "", "")
	if s := h.state(); s.App != "netflix" || !slices.Equal(s.Keys, []string{"UP"}) || s.Power != "Screen Off" {
		t.Errorf("app %q, keys %q, power %q", s.App, s.Keys, s.Power)
	}
	h.sim.Set(to{"power": "off"})
	for _, args := range [][]string{{"app"}, {"app", "netflix"}, {"close", "netflix"}, {"close"}, {"input"}, {"input", "2"}, {"key", "up"}, {"key"}} {
		h.Home.Beam(args...).WantMatch(1, "", unreachable(h.host))
	}
	h.Home.Beam("notify", "hi").Want(1, "", "lgtv: the TV couldn't be reached; no notification sent\n")
	h.Home.Beam("notify").Want(1, "", notifyUsage)
	h.wantPower("off")
}

func TestLGPublicApps_LinkedSpeaker(t *testing.T) {
	h := newTV(t)
	h.speaker()
	h.Home.Beam("input", "2").Want(0, "switched to HDMI_2 (PC)\n", "")
	h.Home.Beam("notify", "hi").Want(0, "", "")
	h.Home.Beam("key", "up").Want(0, "", "")
	if got := h.state().Toasts; !slices.Equal(got, []string{"hi"}) {
		t.Errorf("toasts = %q", got)
	}
}

func TestLGPublicApps_TVCommands(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("tv", "input").Want(0, lastInputs, "")
	h.Home.Beam("tv", "notify", "hi").Want(0, "", "")
	if got := h.state().Toasts; !slices.Equal(got, []string{"hi"}) {
		t.Errorf("toasts = %q", got)
	}
}

func TestLGPublicApps_ChooseTV(t *testing.T) {
	h := newTwoTVs(t)
	h.Home.Beam("bedroom", "input", "2").Want(0, "switched to HDMI_2 (PC)\n", "")
	h.Home.Beam("bed", "notify", "hi").Want(0, "", "")
	h.Home.Beam("-t", "bedroom", "app", "netflix").Want(0, "launched Netflix\n", "")
	living, bedroom := h.state(), stateOf(t, h.sim2)
	if living.App != liveTV || bedroom.App != "netflix" || len(living.Toasts) != 0 || !slices.Equal(bedroom.Toasts, []string{"hi"}) {
		t.Errorf("living %q %q; bedroom %q %q", living.App, living.Toasts, bedroom.App, bedroom.Toasts)
	}
	h.Home.Beam("bed", "close", "netflix").Want(0, "closed Netflix\nback to HDMI 2\n", "")
	if got := stateOf(t, h.sim2).App; got != "com.webos.app.hdmi2" {
		t.Errorf("bedroom app = %q", got)
	}
	h.Home.Beam("bed", "apps", "--all").Want(0, baseApps, "")
	h.Home.Beam("-t", "bedroom", "apps", "--all", "--json").Want(0, lastAppsAllJSON, "")
	h.tvs("living", tvSettings("living", "lg", h.host), tvSettings("input", "lg", h.host2))
	h.Home.Beam("input").Want(0, lastInputs, "")
	h.baseWantApp(liveTV)
}

func TestLGPublicApps_CastingOnlyTV(t *testing.T) {
	h := newTV(t)
	h.tvs("living", tvSettings("living", "lg", h.host), tvSettings("box", "dlna", "127.0.0.9"))
	for _, args := range [][]string{{"box", "app", "netflix"}, {"-t", "box", "input"}, {"box", "key", "up"}, {"box", "close", "netflix"}} {
		p := h.Home.Beam(args...)
		if p.Code != 1 || !strings.Contains(p.Err, "is set up for casting only") {
			t.Errorf("beam %v: exit %d, stderr %q", args, p.Code, p.Err)
		}
	}
	h.Home.Beam("box", "notify", "x").Want(2, "", "beam: the box (dlna) can't show a message\n")
}
