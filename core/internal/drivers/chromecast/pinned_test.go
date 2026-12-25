package chromecast

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// A guest's TV is only ever used at its address (device.Config.Pinned): nothing is searched for.
func TestAPinnedCastDeviceIsntLookedFor(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	t.Setenv("CAST_HOST", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := config.WritePrivate(filepath.Join(config.StateDir(), "known", "chromecast.den.json"),
		[]byte(`{"host":"192.0.2.1","mac":"02:00:00:00:00:51","id":"its-id"}`)); err != nil {
		t.Fatal(err)
	}
	for _, pinned := range []bool{false, true} {
		d := New(device.Config{Kind: "chromecast", Name: "den", Host: "192.0.2.1", Pinned: pinned}).(*Driver)
		searches := 0
		d.known.Knock = func(context.Context, string) bool { return false }
		d.known.Again = func(context.Context, func(context.Context, string) bool) string { searches++; return "" }
		if h, err := d.Host(t.Context()); h != "192.0.2.1" || err != nil || (searches == 0) != pinned {
			t.Errorf("pinned %v: %q, %v, %d searches", pinned, h, err, searches)
		}
	}
}
