package sonos

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestID(t *testing.T) {
	den, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	if err != nil {
		t.Fatal(err)
	}
	defer den.Close()
	t.Setenv("BEAM_SONOS_PORT", strconv.Itoa(den.Port()))
	if id, said := ID(context.Background(), device.SpeakerConfig{Host: "127.0.0.1"}); !said || id != den.State().UID {
		t.Errorf("%q, %v", id, said)
	}
	if n := len(den.State().Actions); n != 0 {
		t.Errorf("it was asked to do %d things", n)
	}
	den.Close()
	if id, said := ID(context.Background(), device.SpeakerConfig{Host: "127.0.0.1"}); said || id != "" {
		t.Errorf("nothing there: %q, %v", id, said)
	}
}

// Only what a Sonos says of itself is an id.
func TestIDOfOthers(t *testing.T) {
	page := func(kind, udn string) string {
		return `<root xmlns="urn:schemas-upnp-org:device-1-0"><device><deviceType>` + kind + `</deviceType><UDN>` + udn + `</UDN>` +
			`<deviceList><device><UDN>uuid:RINCON_0_MR</UDN></device></deviceList></device></root>`
	}
	const player = "urn:schemas-upnp-org:device:ZonePlayer:1"
	for name, tc := range map[string]struct {
		status int
		body   string
		id     string
		said   bool
	}{
		"a Sonos":        {200, page(player, "uuid:RINCON_1"), "RINCON_1", true},
		"with spaces":    {200, page(" "+player+"\n", "\n uuid:RINCON_1 "), "RINCON_1", true},
		"another make":   {200, page("urn:schemas-upnp-org:device:MediaRenderer:1", "uuid:RINCON_1"), "", true},
		"another id":     {200, page(player, "uuid:5bb2a2d0"), "", true},
		"no id":          {200, page(player, "uuid:RINCON_"), "", true},
		"one too long":   {200, page(player, "uuid:RINCON_"+strings.Repeat("A", 200)), "", true},
		"not a document": {200, "<html>", "", false},
		"refused":        {503, page(player, "uuid:RINCON_1"), "", false},
		"sent elsewhere": {302, "", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/xml/device_description.xml" {
					t.Errorf("asked %s %s", r.Method, r.URL)
				}
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			t.Setenv("BEAM_SONOS_PORT", strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port))
			if id, said := ID(context.Background(), device.SpeakerConfig{Host: "127.0.0.1"}); id != tc.id || said != tc.said {
				t.Errorf("%q, %v", id, said)
			}
		})
	}
}
