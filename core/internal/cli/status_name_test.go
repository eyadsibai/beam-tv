package cli

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/remotecontrol"
	simlg "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// A TV saved by a name has the buttons for its app too, though it's connected to by address.
func TestStatusControlsForATVSavedByName(t *testing.T) {
	sim, err := simlg.Start(simlg.Options{Host: "127.0.0.1"})
	if err != nil {
		t.Skip("needs the TV's ports on 127.0.0.1: ", err)
	}
	defer sim.Close()
	sandbox(t, "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = 'localhost'\n")
	if code := (&beam{stdout: io.Discard, stderr: io.Discard}).run(t.Context(), []string{"mute"}); code != 0 {
		t.Fatalf("pairing: exit %d", code)
	}
	sim.Set(map[string]any{"app": "com.webos.app.hdmi2"})
	var out, errs strings.Builder
	code := (&beam{stdout: &out, stderr: &errs}).run(t.Context(), []string{"status", "--json", "--remote-controls"})
	var got struct{ Contextual remotecontrol.Strip }
	if err := json.Unmarshal([]byte(out.String()), &got); code != 0 || err != nil || got.Contextual.Mode != remotecontrol.HDMI {
		t.Errorf("exit %d, %v, %q: %+v", code, err, errs.String(), got.Contextual)
	}
}

func TestControlsHost(t *testing.T) {
	for _, tc := range []struct{ saved, given, connected, want string }{
		{"192.0.2.1", "", "192.0.2.1", "192.0.2.1"},
		{"192.0.2.1", "", "192.0.2.9", "192.0.2.1"},
		{"tv.lan", "", "192.0.2.9", "192.0.2.9"},
		{"tv.lan", "192.0.2.9", "192.0.2.9", "tv.lan"},
		{"", "", "192.0.2.9", ""},
	} {
		t.Setenv("LGTV_HOST", tc.given)
		if got := controlsHost(device.Info{Kind: "lg", Host: tc.saved}, tc.connected); got != tc.want {
			t.Errorf("%+v: %q", tc, got)
		}
	}
}
