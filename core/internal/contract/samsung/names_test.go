//go:build linux || darwin

package samsung

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestNames_ANumber(t *testing.T)    { names(t, false) }
func TestNames_ALocalName(t *testing.T) { names(t, true) }

func names(t *testing.T, local bool) {
	h := newTV(t)
	home, alternate := h.AlternateAddress(h.host, local)
	h.Home = home
	results := func(host string) ([]contract.CommandWords, int) {
		h.sim.Set(to{"volume": 15, "muted": false, "clear": true})
		h.tv(host)
		var runs []contract.CommandWords
		for _, args := range [][]string{{"key", "UP"}, {"vol", "7"}, {"vol"}, {"status"}} {
			r := h.Beam(args...)
			runs = append(runs, contract.Words(r))
		}
		var s struct{ Volume int }
		h.sim.State(&s)
		return runs, s.Volume
	}
	contract.SameAddress(t, h.host, alternate, results)
}
