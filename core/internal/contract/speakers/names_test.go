//go:build linux || darwin

package speakers

import (
	"fmt"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/sonos"
)

type speakerTrace struct {
	Sonos           []sonos.Action
	HEOS, MusicCast []string
}

func TestNames_ALocalName(t *testing.T) {
	for _, kind := range []string{"sonos", "heos", "musiccast"} {
		t.Run(kind, func(t *testing.T) { names(t, kind, true) })
	}
}

func TestNames_ANumber(t *testing.T) {
	for _, kind := range []string{"heos", "musiccast"} {
		t.Run(kind, func(t *testing.T) { names(t, kind, false) })
	}
}

func names(t *testing.T, kind string, local bool) {
	h := newLinked(t, "room")
	home, alternate := h.AlternateAddress(loopback, local)
	h.Home = home
	contract.SameAddress(t, loopback, alternate, func(host string) ([]contract.CommandWords, speakerTrace) {
		set(t, h.sonos, to{"volume": 25, "muted": false, "playback": "PLAYING", "clear": true})
		set(t, h.heos, to{"reset": true})
		set(t, h.mc, to{"reset": true})
		var fields []string
		if kind == "heos" {
			fields = append(fields, fmt.Sprintf("port = %d", h.heos.Port()))
		}
		if kind == "musiccast" {
			fields = append(fields, fmt.Sprintf("port = %d", h.mc.Port()))
		}
		h.configured("room", []string{speakerTable("room", kind, host, fields...)})
		runs := []contract.CommandWords{contract.Words(h.Beam("vol", "7")), contract.Words(h.Beam("vol")), contract.Words(h.Beam("mute"))}
		actions := h.sonos.State().Actions
		for i := range actions {
			actions[i].Agent = ""
		}
		return runs, speakerTrace{actions, calls(h.heos), paths(h.mc)}
	})
}
