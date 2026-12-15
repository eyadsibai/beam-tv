//go:build linux || darwin

package apps

// What beam status --json calls the app on screen (tv.app_name), the same in every remote,
// and for a webOS screen that isn't an app, the key the Omarchy bar translates it by
// (tv.app_builtin). The TV here is a DLNA one, whose status says what its player is doing
// as its app, in lower case: a stand-in dlna says any app ID there. An LG TV's own, through
// the simulator, is in test_beam_status.py.

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestStatus_TheAppOnScreen(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Config(`BEAM_TV=box`, `BEAM_TV_box="dlna `+boxHost+`"`)
	h.Stub("dlna", `case "$1" in state) tr % . <"$HOME/dlna-state" ;; volume) echo 12 ;; *) exit 1 ;; esac`)
	h.Stub("tv-screen", "exit 1")
	for _, c := range []struct{ app, name, builtin string }{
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
		{"?", "", ""},
		{"", "", ""},
	} {
		// (its dots written as % in the file, which the harness's seal would take for a name on the network)
		h.File("dlna-state", strings.ReplaceAll(c.app, ".", "%")+"\n", 0o600)
		os.Remove(h.Path("core-runs")) // what beam-core was last run with, the ID among it
		r := h.Beam("status", "--json")
		var raw struct {
			TV map[string]any `json:"tv"`
		}
		if r.Code != 0 || json.Unmarshal([]byte(r.Out), &raw) != nil {
			t.Fatalf("%q: exit %d, stdout %q, stderr %q", c.app, r.Code, r.Out, r.Err)
		}
		app, _ := raw.TV["app"].(string)
		name, _ := raw.TV["app_name"].(string)
		builtin, _ := raw.TV["app_builtin"].(string)
		if app != c.app || name != c.name || builtin != c.builtin {
			t.Errorf("%q: app %q, app_name %q, app_builtin %q; want %q, %q", c.app, app, name, builtin, c.name, c.builtin)
		}
	}
}
