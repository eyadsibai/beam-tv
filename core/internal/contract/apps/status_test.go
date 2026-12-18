//go:build linux || darwin

package apps

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

func TestStatus_NamesTheAppAfterTheTVAnswers(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.Config("BEAM_TV=living", `BEAM_TV_living="lg `+sim.Host()+`"`)
	h.Beam("vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	must(t, os.Remove(h.Path("core-runs")))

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
	runs := h.CoreRuns()
	slices.Sort(runs) // the shell asks for the TV and the sleep timers in parallel
	if contract.InGo() {
		wantList(t, "Go dispatch", runs, []string{"beam status --json"})
	} else {
		wantList(t, "Bash dispatch", runs, []string{"beam --app-name " + id, "beam --sleep-timer status --json", "tv status"})
	}
}
