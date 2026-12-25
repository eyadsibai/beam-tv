//go:build linux || darwin

package roku

import (
	"fmt"
	"strings"
	"testing"

	rokusim "github.com/eyadsibai/rimokon/core/internal/sim/roku"
)

func TestFavouriteCacheFollowsTheECPEndpoint(t *testing.T) {
	h := newTV(t)
	h.set(map[string]any{"apps": []map[string]string{{"id": "12", "name": "Netflix"}}})
	other, err := rokusim.Start(rokusim.Options{Host: h.sim.Host(), Port: rokusim.FreePort, SSDPPort: rokusim.FreePort})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.Set(map[string]any{"apps": []map[string]string{{"id": "837", "name": "YouTube"}}}); err != nil {
		t.Fatal(err)
	}
	setPort := func(port int) {
		h.ConfigTOML(fmt.Sprintf("default='living'\napps=['Netflix','YouTube']\n[tv.living]\nkind='roku'\nhost='%s'\napi_port=%d\n", h.sim.Host(), port))
	}
	setPort(h.sim.Port())
	r := h.Run("rimokon", "apps", "--json")
	r.WantMatch(0, `(?s).*"id": "12".*`, "")
	if strings.Contains(r.Out, `"id": "837"`) {
		t.Fatal("unexpected channel on first receiver")
	}
	setPort(other.Port())
	r = h.Run("rimokon", "apps", "--json")
	r.WantMatch(0, `(?s).*"id": "837".*`, "")
	if strings.Contains(r.Out, `"id": "12"`) {
		t.Fatal("favourites reused the old ECP endpoint's cache")
	}
}
