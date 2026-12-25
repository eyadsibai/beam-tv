//go:build linux || darwin

package web

import (
	"fmt"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/roku"
)

// A Roku never says how loud it is, and its mute key turns the sound on as well as off.
func TestAGuestOnARoku(t *testing.T) {
	w := newRemote(t)
	r, err := roku.Start(roku.Options{Host: contract.Loopback(t), Port: roku.FreePort, SSDPPort: roku.FreePort})
	must(t, err)
	t.Cleanup(func() { r.Close() })
	w.ConfigTOML(fmt.Sprintf("default = 'living'\n[tv.living]\nkind = 'roku'\nhost = %q\napi_port = %d\nmac = '02:00:00:00:00:40'\n", r.Host(), r.Port()))
	w.start(startWeb{})
	g := w.guest("1h", 40)

	status := g.does("status", object{})["data"].(object)
	for name, want := range (object{"answers": true, "can_keys": true, "can_media": true, "can_level": false, "volume": nil}) {
		equals(t, status[name], want)
	}
	for _, body := range []object{{"step": "up"}, {"mute": true}, {"mute": false}} {
		equals(t, g.does("volume", body)["ok"], false)
	}
	equals(t, len(r.State().Keys), 0)
	for _, key := range []string{"up", "down", "left", "right", "ok", "back"} {
		equals(t, g.does("key", object{"key": key})["ok"], true)
	}
	equals(t, g.does("volume", object{"step": "down"})["ok"], true)
	for _, cmd := range []string{"rew", "ff"} {
		equals(t, g.does("media", object{"cmd": cmd})["ok"], true)
	}
	for _, cmd := range []string{"stop", "pause"} { // it has no stop, and nothing is playing
		equals(t, g.does("media", object{"cmd": cmd})["ok"], false)
	}
	equals(t, r.State().Keys, []string{"Up", "Down", "Left", "Right", "Select", "Back", "VolumeDown", "Rev", "Fwd"})
}
