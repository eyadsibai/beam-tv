//go:build linux || darwin

package chromecast

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestNames_ANumber(t *testing.T)    { names(t, false) }
func TestNames_ALocalName(t *testing.T) { names(t, true) }

func names(t *testing.T, local bool) {
	h := newCast(t)
	home, alternate := h.AlternateAddress(h.sim.Host(), local)
	h.Home = home
	contract.SameAddress(t, h.sim.Host(), alternate, func(host string) ([]contract.CommandWords, []string) {
		h.reset()
		h.tv(host)
		return []contract.CommandWords{contract.Words(h.Beam("vol", "7")), contract.Words(h.Beam("vol")), contract.Words(h.Beam("status"))}, h.types("receiver")
	})
}
