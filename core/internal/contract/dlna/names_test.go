//go:build linux || darwin

package dlna

import (
	"strconv"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestNames_ANumber(t *testing.T)    { names(t, false) }
func TestNames_ALocalName(t *testing.T) { names(t, true) }

func names(t *testing.T, local bool) {
	r := newRenderer(t)
	h, alternate := contract.New(t).With("DLNA_PORT="+strconv.Itoa(contract.FreePort(t))).AlternateAddress(r.host, local)
	contract.SameAddress(t, r.host, alternate, func(host string) ([]contract.CommandWords, struct{}) {
		r.set("STOPPED", "21")
		return []contract.CommandWords{
			contract.Words(h.Run("dlna", "volume", host, "7")),
			contract.Words(h.Run("dlna", "volume", host)),
			contract.Words(h.Run("dlna", "state", host)),
		}, struct{}{}
	})
}
