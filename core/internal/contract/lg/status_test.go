//go:build linux || darwin

package lg

// beam status, and the sleep timer it says.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatus(t *testing.T) {
	newTV(t).Beam("status").Want(0, status, "")
}

func TestStatus_ThePowerStateTheTVReports(t *testing.T) {
	h := newTV(t)
	for _, state := range []string{"Screen Off", "Active Standby"} {
		h.sim.Set(to{"power": state})
		want := strings.Replace(status, "Active", state, 1)
		if state == "Active Standby" {
			want = strings.Replace(want, liveTV, "?", 1) // no app on screen in standby, as a real LG (#628)
		}
		h.Beam("status").Want(0, want, "")
	}
}

func TestStatus_PowerLeftOutWhenTheTVWontSay(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"errors": to{"ssap://com.webos.service.tvpower/power/getPowerState": "401 insufficient permissions"}})
	h.Beam("status").Want(0, strings.TrimPrefix(status, "power:   Active\n"), "")
}

func TestStatus_Muted(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"muted": true})
	h.Beam("status").Want(0, muted, "")
}

func TestStatus_ARefusedRequestAfterThePower(t *testing.T) {
	// lgtv printed what it had before the refusal; beam status still exits 0
	h := newTV(t)
	h.sim.Set(to{"errors": to{"ssap://com.webos.applicationManager/getForegroundAppInfo": "401 insufficient permissions"}})
	h.Beam("status").Want(0, "power:   Active\n", "lgtv: status failed: 401 insufficient permissions\n")
}

func TestStatus_TheTVOff(t *testing.T) {
	// beam status exits 0 even then (the TV's own status would exit 1)
	h := newTV(t)
	h.sim.Set(to{"power": "off"})
	h.Beam("status").WantMatch(0, "", unreachable(h.host))
}

func TestStatus_ATVThatForgotTheKeyAsksAgain(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"forget": true})
	h.Beam("status").Want(0, status, prompt)
	h.Beam("status").Want(0, status, "")
}

func TestStatus_JSON(t *testing.T) {
	h := newTV(t)
	h.Beam("status", "--json").Want(0, h.statusJSON(), "")
}

// The app on screen by name, the same in every remote; for a webOS screen that isn't an app,
// the key the bar translates; whatever the app's ID, the TV's own included. (These were a DLNA
// TV's, through a stand-in dlna tool that the Go driver doesn't run.)
func TestStatus_JSONNamesTheAppOnScreen(t *testing.T) {
	h := newTV(t)
	for _, c := range [][3]string{{"netflix", "Netflix", ""},
		{"youtube.leanback.v4", "YouTube", ""},
		{"com.netflix.ninja", "Netflix", ""},
		{"cdp-30", "Plex", ""},
		{"plex", "Plex", ""},
		{"shahid", "Shahid", ""},
		{"3201907018807", "Netflix", ""},
		{"org.tizen.browser", "Internet", ""},
		{"net.mbc.shahid-lgapp", "Shahid", ""},
		{"com.example.cool_player-webos", "Cool player", ""},
		{"com.example.app-tv", "App", ""},
		{"com.example.thing__x-app", "Thing x", ""},
		{"com.webos.app.livetv", "Live TV", "liveTv"},
		{"com.webos.app.miracast", "Screen Share", "screenShare"},
		{"com.palmdts.devmode", "Developer Mode", "devMode"},
		{"com.webos.app.home", "Home", "home"},
		{"com.webos.app.browser", "Browser", "browser"},
		{"com.webos.app.photovideo", "Photos & videos", "photos"},
		{"com.webos.app.mediadiscovery", "Media player", "mediaPlayer"},
		{"com.webos.app.dlnadmr", "Casting", "casting"},
		{"com.webos.app.hdmi2", "HDMI 2", ""},
		{"x.hdmi3y", "HDMI 3", ""},
		{"playing", "Playing", ""},
		{"no_media_present", "No media present", ""},
		{"élan.ñu", "Ñu", ""},
		{"?", "", ""}} { // (no app at all: TestStatus_JSONWithTheTVOff)
		h.sim.Set(to{"app": c[0]})
		os.Remove(h.Path("core-runs")) // the bash beam's beam-core --app-name <id>: the seal takes some IDs for names
		h.Beam("status", "--json").Want(0, h.statusJSON(`"app": "`+liveTV+`"`, `"app": "`+c[0]+`"`,
			`"app_name": "Live TV"`, `"app_name": "`+c[1]+`"`, `"app_builtin": "liveTv"`, `"app_builtin": "`+c[2]+`"`), "")
	}
}

func TestStatus_JSONInStandbyIsntOn(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "Active Standby", "muted": true})
	h.Beam("status", "--json").Want(0, h.statusJSON(`"power": "Active"`, `"power": "Active Standby"`,
		`"on": true`, `"on": false`, `"muted": false`, `"muted": true`,
		`"app": "`+liveTV+`"`, `"app": "?"`, `"app_name": "Live TV"`, `"app_name": ""`, `"app_builtin": "liveTv"`, `"app_builtin": ""`), "")
}

func TestStatus_JSONInScreenOffIsOn(t *testing.T) {
	// The panel is dark but the sound plays (#131): on, and screen_off says why it's dark
	h := newTV(t)
	h.sim.Set(to{"power": "Screen Off"})
	h.Beam("status", "--json").Want(0, h.statusJSON(`"power": "Active"`, `"power": "Screen Off"`,
		`"screen_off": false`, `"screen_off": true`), "")
}

func TestStatus_JSONWithTheTVOff(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "off"})
	h.Beam("status", "--json").Want(0, h.statusJSON(`"reachable": true`, `"reachable": false`, `"power": "Active"`, `"power": ""`,
		`"app": "`+liveTV+`"`, `"app": ""`, `"app_name": "Live TV"`, `"app_name": ""`, `"app_builtin": "liveTv"`, `"app_builtin": ""`,
		`"on": true`, `"on": false`, `"volume": 12`, `"volume": null`), "")
}

func TestStatus_JSONListsWhatsSetUp(t *testing.T) {
	h := newTV(t)
	h.scene("movie", "# Lights down, the TV on\ntv on\n")
	h.scene("bare", "tv off\n")
	h.scene(".hidden", "# no\n")
	h.tvs("living", tvSettings("living", "lg", h.host, "mac = '"+mac+"'"), tvSettings("box", "dlna", "127.0.0.9", "speaker = 'x'"), tvSettings("desk", "cec", "auto"))
	h.appendConfig("[speaker.den]\nkind = 'heos'\nhost = '127.0.0.8'")
	tvs := `
    {
      "id": "box",
      "kind": "dlna",
      "can_cast": true,
      "host": "127.0.0.9",
      "speaker": "x",
      "sonos": "x",
      "current": false,
      "default": false,
      "sleep_at": null,
      "sleep_in": null
    },
    {
      "id": "desk",
      "kind": "cec",
      "can_cast": false,
      "host": "auto",
      "speaker": "",
      "sonos": "",
      "current": false,
      "default": false,
      "sleep_at": null,
      "sleep_in": null
    }
  ],
  "speakers": [
    {
      "id": "den",
      "kind": "heos",
      "host": "127.0.0.8",
      "current": false
    }
  ],
  "scenes": [
    {
      "name": "bare",
      "description": ""
    },
    {
      "name": "movie",
      "description": "Lights down, the TV on"
    }
  ],`
	h.Beam("status", "--json").Want(0, h.statusJSON("      \"sleep_in\": null\n    }\n  ],\n  \"speakers\": [],\n  \"scenes\": [],",
		"      \"sleep_in\": null\n    },"+tvs), "")
}

// timer is a sleep timer, as Beam keeps one: a record, and a waiting process holding a lock
// on its pidfile (here the test holds it). It's the record's path.
func (h *home) timer(tv string, secs float64) string {
	h.t.Helper()
	dir := h.Path("run/beam-sleep")
	must(h.t, os.MkdirAll(dir, 0o700))
	sleep, err := exec.LookPath("sleep")
	must(h.t, err)
	waiting := exec.Command(sleep, "60") // the process cancel stops
	must(h.t, waiting.Start())
	h.t.Cleanup(func() { waiting.Process.Kill(); waiting.Wait() })
	rec, err := json.Marshal(map[string]any{"tv": tv, "token": "abc123", "at": float64(time.Now().UnixNano())/1e9 + secs,
		"via": "process", "pid": waiting.Process.Pid, "beam": h.beamPath(), "is": map[string]any{"kind": "lg", "host": h.host}})
	must(h.t, err)
	path := filepath.Join(dir, tv+".json")
	must(h.t, os.WriteFile(path, rec, 0o600))
	lock, err := os.OpenFile(filepath.Join(dir, tv+".abc123.pid"), os.O_RDWR|os.O_CREATE, 0o600)
	must(h.t, err)
	h.t.Cleanup(func() { lock.Close() })
	must(h.t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestSleepTimer_StatusSaysWhenTheTVTurnsOff(t *testing.T) {
	h := newTV(t)
	h.timer("living", 2700)
	h.Beam("status").Want(0, status+"sleep:   off in 45 min\n", "")
}

func TestSleepTimer_AnotherTVsTimerIsntThisOnes(t *testing.T) {
	h := newTV(t)
	h.timer("bedroom", 2700)
	h.Beam("status").Want(0, status, "")
}

func TestSleepTimer_JSONHasIt(t *testing.T) {
	h := newTV(t)
	h.timer("living", 2700)
	r := h.Beam("status", "--json")
	if r.Code != 0 {
		t.Fatalf("beam status --json: exit %d, %q", r.Code, r.Err)
	}
	var got struct {
		TV struct {
			At any `json:"sleep_at"`
			In any `json:"sleep_in"`
		} `json:"tv"`
	}
	must(t, json.Unmarshal([]byte(r.Out), &got))
	if at, _ := got.TV.At.(string); !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d[+-]\d\d:\d\d$`).MatchString(at) {
		t.Errorf("sleep_at is %#v, want a time", got.TV.At)
	}
	if in, ok := got.TV.In.(float64); !ok || in != float64(int(in)) || in < 2690 || in > 2700 {
		t.Errorf("sleep_in is %#v, want 2690 to 2700", got.TV.In)
	}
}

func TestSleepTimer_OffCancelsIt(t *testing.T) {
	h := newTV(t)
	rec := h.timer("living", 2700)
	h.Beam("off").Want(0, "", "")
	if exists(rec) {
		t.Error("the timer is still there")
	}
	h.untilOff()
}

func TestSleepTimer_ButNotWhenItsTheTimerTurningItOff(t *testing.T) {
	h := newTV(t)
	rec := h.timer("living", 2700)
	h.Home.Beam("--sleep-timer", "off", "living", "abc123").Want(0, "", "")
	h.untilOff()
	if !exists(rec) {
		t.Error("the timer is gone")
	}
}

// A level outside 0-100 from the TV isn't one: beam says it doesn't know it, as when the
// TV leaves it out, instead of passing it on to the bar (#643)
func TestStatus_ALevelOutOfRangeIsUnknown(t *testing.T) {
	h := newTV(t)
	for _, level := range []int{150, 101, -1} {
		h.sim.Set(to{"volume": level})
		h.Beam("tv", "vol").Want(0, "volume:  ? \n", "")
		h.Beam("status").Want(0, strings.Replace(status, "volume:  12 ", "volume:  ? ", 1), "")
		h.Beam("status", "--json").Want(0, h.statusJSON(`"volume": 12,`, `"volume": null,`), "")
	}
	for _, level := range []int{0, 100} {
		h.sim.Set(to{"volume": level})
		h.Beam("tv", "vol").Want(0, fmt.Sprintf("volume:  %d \n", level), "")
	}
}
