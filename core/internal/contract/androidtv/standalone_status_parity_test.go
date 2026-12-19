//go:build linux || darwin

package androidtv

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// The original status JSON contract held a Spotify session at 1:02:03 and then
// removed the media-session data, while the same TV and app stayed on.
func TestStatus_JSONSpotifyAtAnHourAndThenNothing(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"app": "com.spotify.tv.android", "volume": 12})
	uptime := fixture("adb/uptime.txt")
	dump := fixture("adb/dumpsys-media_session-14.txt")
	// The fixture's uptime is ten seconds after this session's last update.
	// At speed 1 its position of 1:01:53 becomes 1:02:03.
	dump = strings.Replace(dump, "position=60000,", "position=3713000,", 1)
	h.withADB(map[string]string{"dump": uptime + dump})
	playing := func() any {
		t.Helper()
		r := h.Beam("status", "--json")
		if r.Code != 0 || r.Err != "" {
			t.Fatalf("status --json: exit %d, stderr %q", r.Code, r.Err)
		}
		var got struct {
			TV map[string]any
		}
		must(t, json.Unmarshal([]byte(r.Out), &got))
		p, ok := got.TV["playing"]
		if !ok {
			t.Fatal("status --json omitted tv.playing")
		}
		return p
	}
	want := map[string]any{
		"app": "com.spotify.tv.android", "title": "Bohemian Rhapsody",
		"channel": "Queen", "state": "playing", "position": float64(3723), "duration": nil,
	}
	if got := playing(); !reflect.DeepEqual(got, want) {
		t.Errorf("playing = %v, want %v", got, want)
	}
	h.adb(map[string]string{"dump": uptime})
	if got := playing(); got != nil {
		t.Errorf("tv.playing = %v with no media session, want null", got)
	}
}
