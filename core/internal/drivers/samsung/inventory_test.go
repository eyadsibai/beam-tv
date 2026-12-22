package samsung

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

func TestInventoryUnknownPowerAndNoRedirect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	conf := device.Config{Name: "living", Kind: "samsung", Host: "127.0.0.1"}
	tv := newFakeTV(t)
	d := tv.driver()
	tv.set(func() { tv.info = `={"device":{"name":"TV"}}` })
	out := d.Inventory(context.Background(), conf)
	if !out.Reachable || out.Power != "" || out.Volume == nil || *out.Volume != 15 {
		t.Fatalf("missing power wrongly inferred: %+v", out)
	}
	var landed atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		landed.Store(true)
		fmt.Fprint(w, `{"device":{"name":"Other","PowerState":"on"}}`)
	}))
	defer other.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer redirect.Close()
	d.infoPort = port(redirect)
	out = d.Inventory(context.Background(), conf)
	if out.Reachable || landed.Load() {
		t.Fatal("inventory followed a device's redirect")
	}
}
