//go:build linux || darwin

package scenes

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestDocsExampleMovieAndTargetSelection(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	h := contract.New(t).With("BEAM_TEST_NO_WOL=1")
	living := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	bed := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	spk, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { spk.Close() })
	h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", spk.Port()))
	h.ConfigTOML(fmt.Sprintf(
		"default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '%s'\nmac = 'aa:bb:cc:dd:ee:ff'\nspeaker = 'kitchen'\n[tv.bedroom]\nkind = 'lg'\nhost = '%s'\n[speaker.kitchen]\nkind = 'sonos'\nhost = '127.0.0.1'\n", living.Host(), bed.Host()))
	data, err := os.ReadFile(contract.Repo("examples/scenes/movie"))
	must(t, err)
	if !strings.Contains(string(data), "tv on\nwait-tv\nvol 28\ntv app plex\n") {
		t.Fatal("movie scene differs from README and website")
	}
	scene(t, h, "movie", string(data))
	h.Beam("scenes").Want(0, "movie\n", "")
	r := h.Beam("movie")
	if r.Code != 0 || !strings.Contains(r.Out, "launched Plex") {
		t.Fatalf("movie exit %d: %q %q", r.Code, r.Out, r.Err)
	}
	var state lg.State
	living.State(&state)
	if state.App != "cdp-30" || state.Volume != 12 || spk.State().Volume != 28 {
		t.Fatalf("movie wrong TV app %s volume %d or speaker volume %d", state.App, state.Volume, spk.State().Volume)
	}
	t.Log("movie: exact four-line scene, exit 0, Plex, TV volume unchanged, linked Sonos 28")
	// Both forms in the docs send the volume to the explicitly named TV.
	for _, args := range [][]string{{"-t", "bedroom", "vol", "20"}, {"bedroom", "vol", "20"}} {
		bed.Set(map[string]any{"volume": 12})
		r = h.Beam(args...)
		if r.Code != 0 {
			t.Fatalf("TV selection %v: %d, %q", args, r.Code, r.Err)
		}
		bed.State(&state)
		if state.Volume != 20 || spk.State().Volume != 28 {
			t.Fatal("TV selection changed wrong device")
		}
	}
	t.Log("explicit -t and TV-name-first: exit 0 and bedroom volume 20, kitchen untouched")
	h.Beam("-t", "bedroom", "-s", "kitchen", "vol", "21").Want(0, "", "")
	bed.State(&state)
	if state.Volume != 20 || spk.State().Volume != 21 {
		t.Fatal("explicit speaker selection did not override TV audio")
	}
	t.Log("combined -t and -s: selected TV volume untouched, selected speaker 21")
	h.Beam("use", "bedroom").Want(0, "commands now go to bedroom\n", "")
	h.Beam("link", "kitchen").Want(0, "", "")
	h.Beam("-s", "kitchen", "vol", "20").Want(0, "", "")
	if spk.State().Volume != 20 {
		t.Fatal("wrong speaker volume")
	}
	h.Beam("-s", "kitchen", "mute").Want(0, "", "")
	if !spk.State().Muted {
		t.Fatal("speaker not muted")
	}
	h.Beam("-s", "kitchen", "unmute").Want(0, "", "")
	if spk.State().Muted {
		t.Fatal("speaker still muted")
	}
	h.Beam("link", "none").Want(0, "", "")
	if conf, err := os.ReadFile(h.Path("config/beam/config.toml")); err != nil || strings.Count(string(conf), "speaker = 'kitchen'") != 1 {
		t.Fatal("link none did not unlink selected bedroom")
	}
	h.Beam("forget", "bedroom").Want(0, "forgot bedroom\n", "")
	if conf, err := os.ReadFile(h.Path("config/beam/config.toml")); err != nil || strings.Contains(string(conf), "[tv.bedroom]") {
		t.Fatal("forgotten TV still configured")
	}
	t.Log("use/link/volume/mute/unmute/unlink/forget: exact examples exit 0 and checked effects")
}
