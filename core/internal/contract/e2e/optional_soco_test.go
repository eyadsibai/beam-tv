//go:build linux || darwin

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// The external SoCo command is an optional dependency, even for development.
// An explicitly staged, pinned executable can exercise its actual library
// against the same private Sonos simulators without fetching or installing it.
func TestOptionalActualSocoCLI(t *testing.T) {
	path := os.Getenv("BEAM_E2E_SOCO_CLI")
	if path == "" {
		t.Skip("set BEAM_E2E_SOCO_CLI to the optional pinned soco-cli 0.4.82 sonos executable")
	}
	if os.Getenv("BEAM_E2E_SIM") != "1" || !contract.E2ENetwork() {
		t.Fatal("the explicit SoCo CLI witness requires a verified private simulator network")
	}
	if contract.OneLoopback() {
		t.Fatal("the actual SoCo witness requires the two independent simulator addresses")
	}
	if !filepath.IsAbs(path) {
		t.Fatal("BEAM_E2E_SOCO_CLI must be an absolute executable path")
	}
	stat, err := os.Stat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0o111 == 0 {
		t.Fatal("BEAM_E2E_SOCO_CLI must identify a regular executable")
	}
	h := newSpeakerJourney(t)
	h.Home = h.Without("PYTHONDONTWRITEBYTECODE")
	before := tvSound(h)
	// The cached uv executable's shell trampoline also uses realpath.
	// Keep the scratch PATH restricted to the test's explicitly named tools.
	if realpath, err := exec.LookPath("realpath"); err == nil {
		h.Stub("realpath", "exec "+py.ShellQuote(realpath)+` "$@"`)
	}
	h.Stub("sonos", pythonBackedToolCommand(path))
	version := h.Run("sonos", "--version")
	if version.Code != 0 || !regexp.MustCompile(`\b0\.4\.82\b`).MatchString(version.Out) {
		t.Fatalf("the optional SoCo witness requires pinned 0.4.82: exit %d %q %q", version.Code, version.Out, version.Err)
	}

	h.ok("sonos", "pause")
	want(t, h.den.State().Playback, "PAUSED_PLAYBACK")
	// The original external witness pins stdout and successful exit; its
	// interpreter can independently emit a warning on stderr.
	want(t, h.ok("sonos", "state").Out, "PAUSED_PLAYBACK\n")
	want(t, h.ok("sonos", "playback").Out, "PAUSED_PLAYBACK\n")
	h.ok("sonos", "play")
	want(t, h.den.State().Playback, "PLAYING")
	h.ok("sonos", "stop")
	want(t, h.den.State().Playback, "STOPPED")
	contains(t, h.ok("sonos", "track").Out, "Beam test tone")
	r := h.Beam("sonos", "pause")
	want(t, r.Code, 1)
	contains(t, r.Err, "UPnP Error 701")
	h.ok("-s", "kitchen", "sonos", "pause")
	want(t, []string{h.den.State().Playback, h.kitchen.State().Playback}, []string{"STOPPED", "PAUSED_PLAYBACK"})

	// The optional external program must be the actual SoCo library, not
	// simply the stand-in used by the mandatory native journey.
	seen := map[string]bool{}
	for _, a := range h.den.State().Actions {
		switch a.Action {
		case "Play", "Pause", "Stop", "GetPositionInfo":
			agent, _, _ := strings.Cut(a.Agent, "/")
			want(t, agent, "python-requests")
			seen[a.Action] = true
		}
	}
	want(t, seen, map[string]bool{"Play": true, "Pause": true, "Stop": true, "GetPositionInfo": true})
	want(t, len(h.den.State().Unknown), 0)
	tvUntouched(h, before)

	must(t, os.Remove(h.Path("bin/sonos")))
	r = h.Beam("sonos", "play")
	want(t, r.Code, 1)
	contains(t, r.Err, "beam sonos knows volume, relative_volume, mute and playback; for 'play', install soco-cli")
	want(t, h.den.State().Playback, "STOPPED")
}
