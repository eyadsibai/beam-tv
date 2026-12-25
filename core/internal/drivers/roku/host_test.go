package roku

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
)

// Which Rokus can be told apart: one with a MAC address saved, and a port that can be used.
func TestKnownRoku(t *testing.T) {
	for name, c := range map[string]struct {
		fields map[string]string
		known  bool
	}{
		"no MAC address saved": {nil, false},
		"saved":                {map[string]string{"mac": "aa:bb:cc:dd:ee:ff"}, true},
		"not a MAC address":    {map[string]string{"mac": "00:00:00:00:00:00"}, false},
		"not a port":           {map[string]string{"mac": "aa:bb:cc:dd:ee:ff", "api_port": "x"}, false},
	} {
		d := New(device.Config{Kind: "roku", Name: "den", Host: "192.0.2.1", Fields: c.fields}).(*Driver)
		if (d.known != nil) != c.known {
			t.Errorf("%s: known %v", name, d.known != nil)
		}
		if same, told := d.Is(t.Context(), "127.0.0.1"); !c.known && (same || told) {
			t.Errorf("%s: the same %v, told %v", name, same, told)
		}
	}
}

// Another Roku at the address is refused in words that setup goes by, and ROKUTV_HOST's isn't looked for.
func TestAnotherRokuIsErrAnother(t *testing.T) {
	if !errors.Is(errAnother, follow.ErrAnother) {
		t.Error("it isn't follow.ErrAnother")
	}
	d := testDriver(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, identifiedTVInfo("aa:bb:cc:dd:ee:fe")) },
		map[string]string{"mac": "aa:bb:cc:dd:ee:ff"})
	t.Setenv("ROKUTV_HOST", "192.0.2.1")
	if h, err := d.Host(t.Context()); h != "192.0.2.1" || err != nil || !d.elsewhere() {
		t.Errorf("%q, %v", h, err)
	}
	t.Setenv("ROKUTV_HOST", d.cfg.Host)
	if d.elsewhere() {
		t.Error("the address saved is taken for another")
	}
}

// A guest's TV is only ever used at its address (device.Config.Pinned): nothing is searched for.
func TestAPinnedRokuIsntLookedFor(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	for _, pinned := range []bool{false, true} {
		d := New(device.Config{Kind: "roku", Name: "den", Host: "192.0.2.1", Fields: map[string]string{"mac": "aa:bb:cc:dd:ee:ff"}, Pinned: pinned}).(*Driver)
		searches := 0
		d.known.Knock = func(context.Context, string) bool { return false }
		d.known.Again = func(context.Context, func(context.Context, string) bool) string { searches++; return "" }
		if h, err := d.Host(t.Context()); h != "192.0.2.1" || err != nil || (searches == 0) != pinned {
			t.Errorf("pinned %v: %q, %v, %d searches", pinned, h, err, searches)
		}
	}
}

// The saved Roku isn't woken when the command was for the one ROKUTV_HOST gives.
func TestWakeLeavesTheSavedRokuAlone(t *testing.T) {
	t.Setenv("BEAM_TEST_NO_WOL", "1")
	d := testDriver(t, func(w http.ResponseWriter, _ *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			conn.Close()
		}
	}, map[string]string{"mac": "aa:bb:cc:dd:ee:ff"})
	t.Setenv("ROKUTV_HOST", "localhost")
	if msg, err := d.Wake(t.Context()); msg != "" || !errors.Is(err, device.ErrUnreachable) {
		t.Errorf("%q, %v", msg, err)
	}
}
