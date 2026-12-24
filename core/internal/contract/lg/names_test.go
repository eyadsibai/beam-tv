//go:build linux || darwin

package lg

import (
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestNames_ANumber(t *testing.T)    { names(t, false) }
func TestNames_ALocalName(t *testing.T) { names(t, true) }

func names(t *testing.T, local bool) {
	// Its WebSocket, and (shot) a picture fetched from a link the TV sends
	h := newTV(t)
	home, alternate := h.AlternateAddress(h.host, local)
	h.Home = home
	contract.SameAddress(t, h.host, alternate, func(host string) ([]contract.CommandWords, int) {
		h.sim.Set(to{"power": "Active", "volume": 12, "muted": false, "clear": true})
		h.tvs("living", tvSettings("living", "lg", host))
		runs := []contract.CommandWords{contract.Words(h.Beam("tv", "vol", "7")), contract.Words(h.Beam("tv", "vol")), contract.Words(h.Beam("tv", "shot", "-"))}
		return runs, h.state().Volume
	})
}

func TestNames_ASpeakerAsANumber(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	h := newTV(t)
	s, err := sonos.Start(sonos.Options{Host: contract.Loopback(t, sonos.DefaultPort)})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	home, alternate := h.AlternateAddress(s.Host(), false)
	h.Home = home
	contract.SameAddress(t, s.Host(), alternate, func(host string) ([]contract.CommandWords, []sonos.Action) {
		must(t, s.Set(map[string]any{"volume": 25, "muted": false, "playback": "PLAYING", "clear": true}))
		h.ConfigTOML("default = 'living'\n[tv.living]\nspeaker = 'room'\nkind = 'lg'\nhost = '" + (h.host) + "'\n[speaker.room]\nkind = 'sonos'\nhost = '" + (host) + "'\n")
		runs := []contract.CommandWords{contract.Words(h.Beam("vol", "7")), contract.Words(h.Beam("vol")), contract.Words(h.Beam("mute"))}
		actions := s.State().Actions
		for i := range actions {
			actions[i].Agent = ""
		}
		return runs, actions
	})
}
