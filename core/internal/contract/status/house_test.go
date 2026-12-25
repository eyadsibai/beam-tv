//go:build linux || darwin

package status

// beam status --json for whatever is set up: what the remotes draw.

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// nothingSetUp is what beam status --json prints with nothing set up.
const nothingSetUp = `{
  "tv": {
    "id": "",
    "backend": "lg",
    "reachable": false,
    "power": "",
    "app": "",
    "name": "",
    "app_name": "",
    "app_builtin": "",
    "on": false,
    "screen_off": false,
    "volume": null,
    "muted": false,
    "sleep_at": null,
    "sleep_in": null,
    "playing": null,
    "kind_name": "LG webOS",
    "can_cast": true,
    "can_keys": true,
    "can_type": true,
    "can_youtube": true,
    "can_youtube_search": true,
    "can_level": true
  },
  "speaker": {
    "id": "",
    "kind": "",
    "host": "",
    "reachable": false,
    "volume": null,
    "muted": false,
    "playback": "",
    "can_play_pause": false
  },
  "screen": {},
  "setup": {
    "configured": false
  },
  "tvs": [],
  "speakers": [],
  "scenes": [],
  "sonos": {
    "id": "",
    "kind": "",
    "host": "",
    "reachable": false,
    "volume": null,
    "muted": false,
    "playback": "",
    "can_play_pause": false
  }
}
`

func TestStatus_NothingSetUp(t *testing.T) {
	// What the bar shows its Set up button for: it still answers, and exits 0
	h := newHome(t)
	h.Stub("tv-screen", "exit 1")
	h.Beam("status", "--json").Want(0, nothingSetUp, "")
}

func TestStatusOfAHouse_EverythingAtOnce(t *testing.T) {
	h := newTV(t)
	h.config(strings.Replace(others, "127.0.0.50", "127.0.0.1", 1), "tv.living.speaker = 'arc'\n")
	h.scene("movie", "# Lights down\\, sound up\n# and more\ntv on\n")
	h.scene("plain", "tv on\n")
	h.mkdir(scenes + "/folder")
	h.Stub("tv-screen", `[ "$*" = "status --json" ] && echo '{"active": true, "layout": "extend"}'`)
	h.sim.Set(to{"volume": 7, "muted": true})
	r := h.with("BEAM_SONOS_PORT=9").Beam("status", "--json") // nothing answers there
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("beam status --json: exit %d, %q", r.Code, r.Err)
	}
	if want := pyJSON(t, r.Out, true) + "\n"; r.Out != want {
		t.Errorf("it isn't as jq writes it:\n%s\nwant\n%s", r.Out, want)
	}
	if got, want := keys(t, r.Out), []string{"tv", "speaker", "screen", "setup", "tvs", "speakers", "scenes", "sonos"}; !slices.Equal(got, want) {
		t.Errorf("its parts are %q, want %q", got, want)
	}
	got := decode(t, r.Out).(map[string]any)
	tv := got["tv"].(map[string]any)
	delete(got, "tv")
	wantTV := map[string]any{"id": "living", "backend": "lg", "reachable": true, "app_name": "Live TV", "app_builtin": "liveTv",
		"on": true, "screen_off": false, "volume": 7.0, "muted": true, "sleep_at": nil, "sleep_in": nil, "playing": nil,
		"kind_name": "LG webOS", "can_cast": true, "can_keys": true, "can_type": true, "can_youtube": true, "can_youtube_search": true, "can_level": true}
	for k, want := range wantTV {
		if !reflect.DeepEqual(tv[k], want) {
			t.Errorf("tv.%s is %#v, want %#v", k, tv[k], want)
		}
	}
	row := func(name, kind, host, speaker string, current bool) any {
		return map[string]any{"id": name, "kind": kind, "can_cast": true, "host": host, "speaker": speaker, "sonos": speaker, "current": current, "default": name == "living",
			"sleep_at": nil, "sleep_in": nil}
	}
	speaker := map[string]any{"id": "arc", "kind": "sonos", "host": "127.0.0.1", "reachable": false, "volume": nil,
		"muted": false, "playback": "", "can_play_pause": true}
	want := map[string]any{
		"speaker": speaker, "screen": map[string]any{"active": true, "layout": "extend"}, "setup": map[string]any{"configured": true},
		"tvs": []any{row("living", "lg", h.host, "arc", true), row("box", "dlna", "127.0.0.40", "", false),
			row("kitchen", "chromecast", "127.0.0.45", "", false)},
		"speakers": []any{map[string]any{"id": "arc", "kind": "sonos", "host": "127.0.0.1", "current": true},
			map[string]any{"id": "den", "kind": "heos", "host": "127.0.0.51", "current": false}},
		"scenes": []any{map[string]any{"name": "movie", "description": "Lights down\\, sound up"},
			map[string]any{"name": "plain", "description": ""}},
		"sonos": speaker}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("beam status --json, but its TV, is\n%#v\nwant\n%#v", got, want)
	}
}
