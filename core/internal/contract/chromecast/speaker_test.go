//go:build linux || darwin

package chromecast

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/sonos"
)

func newLinkedSonos(t *testing.T) (*home, *sonos.Sim) {
	t.Helper()
	h := newCast(t)
	// The speaker listens on a random port and shares no fixed ports with
	// Cast. Both simulators can therefore run on a Mac's one loopback address.
	arc, err := sonos.Start(sonos.Options{Host: contract.Loopback(t), Port: sonos.FreePort})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { arc.Close() })
	h.Home = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", arc.Port()))
	h.ConfigTOML("default = 'kitchen'\n[tv.kitchen]\nspeaker = 'arc'\nkind = 'chromecast'\nhost = '" + (h.sim.Host()) + "'\n[speaker.arc]\nkind = 'sonos'\nhost = '" + (arc.Host()) + "'\n")
	return h, arc
}

func TestSpeaker_VolumeIsTheSonos(t *testing.T) {
	h, arc := newLinkedSonos(t)
	h.Beam("vol").Want(0, "25\n", "")
	h.Beam("vol", "40").Want(0, "", "")
	h.Beam("mute").Want(0, "", "")
	if s := arc.State(); s.Volume != 40 || !s.Muted {
		t.Errorf("Sonos volume %d, muted %t; want 40, muted", s.Volume, s.Muted)
	}
	h.Beam("unmute").Want(0, "", "")
	if arc.State().Muted {
		t.Error("Sonos stayed muted")
	}
	h.wantNoMessages()
}

func TestSpeaker_StatusIncludesSonos(t *testing.T) {
	h, arc := newLinkedSonos(t)
	r := h.Beam("status")
	r.WantMatch(0, `(?s).*\nsonos:   volume 25, PLAYING\n`, "")
	if !strings.Contains(r.Out, "volume:  30") {
		t.Errorf("status lacks the Cast volume: %q", r.Out)
	}

	r = h.Beam("status", "--json")
	r.WantMatch(0, `(?s).+`, "")
	var doc struct {
		Speaker, Sonos map[string]any
		TV             struct{ Volume int }
	}
	if err := json.Unmarshal([]byte(r.Out), &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"id": "arc", "kind": "sonos", "host": arc.Host(), "playback": "PLAYING",
		"volume": float64(25), "reachable": true, "muted": false, "can_play_pause": false}
	if !reflect.DeepEqual(doc.Speaker, want) || !reflect.DeepEqual(doc.Sonos, want) || doc.TV.Volume != 30 {
		t.Errorf("speaker status %+v, sonos %+v, Cast volume %d; want %+v and Cast volume 30", doc.Speaker, doc.Sonos, doc.TV.Volume, want)
	}
}

func TestSpeaker_TVVolumeIsTheCast(t *testing.T) {
	h, arc := newLinkedSonos(t)
	for _, c := range []struct {
		args []string
		out  string
	}{
		{[]string{"tv", "vol"}, "30\n"},
		{[]string{"tv", "vol", "20"}, "20\n"},
		{[]string{"kitchen", "tv", "vol"}, "20\n"},
		{[]string{"tv", "mute"}, ""},
	} {
		h.Beam(c.args...).Want(0, c.out, "")
	}
	h.wantVolume(20, true)
	h.Beam("tv", "unmute").Want(0, "", "")
	h.wantVolume(20, false)
	if actions := arc.State().Actions; len(actions) != 0 {
		t.Errorf("TV commands contacted the Sonos: %v", actions)
	}
}
