//go:build linux || darwin

package setup

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestRemoteSetupAndControl(t *testing.T) {
	h := newHome(t)
	const here = lgIP
	h.write("")
	h.Stub("tv-screen", "exit 1")
	home := h.With("BEAM_NO_DISCOVERY=")
	run := func(args ...string) *contract.LabResult {
		return h.lab.Beam(home, []contract.Device{tv("lg", here)}, args...)
	}
	result := run("setup", "--remote", here, "--kind", "lg", "--name", "den")
	if result.Code != 0 || !strings.Contains(h.conf(), "remote = true") || !strings.Contains(h.conf(), here) || strings.Contains(h.conf(), "mac =") {
		t.Fatalf("%d %s: %s", result.Code, result.Err, h.conf())
	}
	if r := run("vol", "24"); r.Code != 0 {
		t.Fatalf("control: %d %s", r.Code, r.Err)
	}
	if r := run("status", "--json"); r.Code != 0 || !strings.Contains(strings.ReplaceAll(r.Out, " ", ""), `"via":"routed"`) {
		t.Fatalf("status: %d %s %s", r.Code, r.Err, r.Out)
	}
	for _, args := range [][]string{{"cast", "some.mp4"}, {"screen", "mirror"}, {"on"}} {
		r := run(args...)
		if r.Code == 0 || !strings.Contains(r.Err, "remote route") {
			t.Errorf("%s: %d %s", args[0], r.Code, r.Err)
		}
	}
}
