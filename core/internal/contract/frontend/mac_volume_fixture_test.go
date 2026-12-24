//go:build linux || darwin

package frontend

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func macAudioFixture(t *testing.T) (*contract.Home, *contract.Sim) {
	t.Helper()
	h := contract.New(t).With("BEAM_TEST_NO_WOL=1")
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	// Sonos can share the Mac's single loopback address on a random port.
	// The LG already holds the fixed-port turn for this test.
	speaker, err := sonos.Start(sonos.Options{Host: contract.Loopback(t), Port: sonos.FreePort})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { speaker.Close() })
	h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", speaker.Port()))
	h.ConfigTOML(fmt.Sprintf("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = %s\n[speaker.arc]\nkind = 'sonos'\nhost = %s\n", contract.TOMLString(tv.Host()), contract.TOMLString(speaker.Host())))
	h.Beam("-t", "living", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	return h, tv
}

// The native app's fixture must run on a single loopback address, even when
// validating it on a Linux development machine without Swift.
func TestMacAudioFixtureOnOneLoopback(t *testing.T) {
	t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "1")
	h, _ := macAudioFixture(t)
	h.Beam("-s", "=arc", "vol").Want(0, "25\n", "")
	h.Beam("-t", "=living", "vol").Want(0, "volume:  12 \n", "")
	result := h.Beam("-s", "=arc", "status", "--json", "--target")
	if result.Code != 0 {
		t.Fatalf("selected speaker status: exit %d, %s", result.Code, result.Err)
	}
	var status struct {
		TV struct {
			ID, Endpoint string
			Volume       int
			Reachable    bool
		}
		Speaker struct {
			ID               string
			Volume           int
			Reachable, Muted bool
		}
	}
	if err := json.Unmarshal([]byte(result.Out), &status); err != nil {
		t.Fatal(err)
	}
	if status.TV.ID != "living" || status.TV.Endpoint == "" || !status.TV.Reachable || status.TV.Volume != 12 || status.Speaker.ID != "arc" || !status.Speaker.Reachable || status.Speaker.Volume != 25 || status.Speaker.Muted {
		t.Fatal("the one-loopback fixture did not report the TV and selected speaker independently")
	}
}
