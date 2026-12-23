//go:build linux || darwin

package apps

import (
	"encoding/json"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestStatus_NamesTheAppAfterTheTVAnswers(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '" + (sim.Host()) + "'\n")
	h.Beam("vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")

	const id = "com.webos.app.livetv"
	r := h.Beam("status", "--json")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("beam status --json: exit %d, stderr %q", r.Code, r.Err)
	}
	var state struct {
		TV struct {
			App     string
			Name    string `json:"app_name"`
			Builtin string `json:"app_builtin"`
		}
	}
	must(t, json.Unmarshal([]byte(r.Out), &state))
	if state.TV.App != id || state.TV.Name != "Live TV" || state.TV.Builtin != "liveTv" {
		t.Errorf("app on screen: %+v", state.TV)
	}
}
