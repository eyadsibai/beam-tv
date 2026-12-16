//go:build linux || darwin

package mcp

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

// The whole way to a TV, for what people ask of it: the TVs, the volume, a file cast, a scene.
// The TV called living is the LG simulator, paired; bedroom is an LG that isn't there. cast is a
// stand-in that notes how it was run, in tool-calls.

type realHome struct {
	*home
	sim  *contract.Sim
	host string
}

func newRealHome(t *testing.T) *realHome {
	t.Helper()
	h := &realHome{home: newHome(t)}
	h.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.host = h.sim.Host()
	h.Stub("cast", `echo "$BEAM_TV cast $* $(cat)" >>'`+h.Path("tool-calls")+`'`)
	h.config("BEAM_TV=living")
	if r := h.Beam("tv", "status"); r.Code != 0 { // pairs
		t.Fatalf("beam tv status: %d, %q", r.Code, r.Err)
	}
	return h
}

// config is the config: the current TV's line, then living and bedroom.
func (h *realHome) config(current string) {
	h.Config(current, `BEAM_TV_living="lg `+h.host+`"`, `BEAM_TV_bedroom="lg 127.0.0.30"`)
}

func (h *realHome) state() (s lg.State) {
	h.sim.State(&s)
	return s
}

func TestRealBeamTheTVsTheVolumeAndAFile(t *testing.T) {
	h := newRealHome(t)
	video := h.Path("film.mkv")
	h.File("film.mkv", "x", 0o600)
	c := h.start(h.Start("mcp"))
	var tvs []map[string]any
	must(t, json.Unmarshal([]byte(c.ok("list_tvs", nil)), &tvs))
	current := map[string]any{}
	for _, tv := range tvs {
		current[tv["name"].(string)] = tv["current"]
	}
	if want := map[string]any{"living": true, "bedroom": false}; !reflect.DeepEqual(current, want) {
		t.Errorf("list_tvs: %v", tvs)
	}
	c.ok("volume", args{"action": "set", "level": 23, "tv": "living"})
	if v := h.state().Volume; v != 23 {
		t.Errorf("the volume is %d, want 23", v)
	}
	c.ok("cast", args{"source": video, "tv": "bedroom"})
	b, err := os.ReadFile(h.Path("tool-calls"))
	must(t, err)
	if got, want := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"), []string{"bedroom cast play --stdin " + realPath(t, video)}; !slices.Equal(got, want) {
		t.Errorf("cast ran as %q, want %q", got, want)
	}
}

func TestRealBeamACurrentTVThatIsGoneDoesNotStopOneThatIsNamed(t *testing.T) {
	h := newRealHome(t)
	h.config("BEAM_TV=gone")
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/night", "tv off\n", 0o600)
	h.File("config/beam/scenes/off", "tv on\n", 0o600)
	c := h.start(h.Start("-t", "living", "mcp"))
	c.ok("list_tvs", nil)
	if r := c.call("volume", args{"action": "up", "tv": "nope"}); !strings.Contains(text(r), "no TV called 'nope'; the TVs are: bedroom, living") {
		t.Errorf("%v", r)
	}
	// A scene called as one of beam's commands would run the command: turn the TV off, here
	if r := c.call("run_scene", args{"name": "off"}); r["isError"] != true {
		t.Errorf("run_scene off: %v", r)
	}
	if p := h.state().Power; p == "off" {
		t.Error("the TV is off")
	}
	c.ok("run_scene", args{"name": "night"})
	if p := h.state().Power; p != "off" {
		t.Errorf("the TV is %q, want off", p)
	}
}
