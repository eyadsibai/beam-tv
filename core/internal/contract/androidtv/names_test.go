//go:build linux || darwin

package androidtv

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
	volume := *h.state().Volume
	results := func(host string) ([]contract.CommandWords, []string) {
		h.sim.Set(to{"volume": volume, "clear": true})
		h.tv(line{host: host})
		var runs []contract.CommandWords
		for _, args := range [][]string{{"vol", "27"}, {"vol"}, {"key", "up"}} {
			r := h.Beam(args...)
			runs = append(runs, contract.Words(r))
		}
		return runs, h.keys()
	}
	contract.SameAddress(t, h.host, alternate, results)
}
