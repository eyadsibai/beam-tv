//go:build linux || darwin

package roku

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"

	rokusim "github.com/eyadsibai/rimokon/core/internal/sim/roku"
)

func TestReplacementStopsRemoteActions(t *testing.T) {
	for _, mode := range []string{"between letters", "unidentified"} {
		t.Run(mode, func(t *testing.T) {
			h := newTV(t)
			other, err := rokusim.Start(rokusim.Options{Host: h.sim.Host(), Port: rokusim.FreePort, SSDPPort: rokusim.FreePort})
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			forward := func(sim *rokusim.Sim) *httputil.ReverseProxy {
				return httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: fmt.Sprintf("%s:%d", sim.Host(), sim.Port())})
			}
			original, replacement := forward(h.sim), forward(other)
			var changed atomic.Bool
			// Model a new occupant of the same IP/port. Requests go to the
			// real simulators, with distinct device-info claims at the proxy.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/query/device-info" {
					mac := "aa:bb:cc:dd:ee:ff"
					if changed.Load() {
						mac = "aa:bb:cc:dd:ee:fe"
					} else if mode == "unidentified" {
						mac = ""
						changed.Store(true)
					}
					fmt.Fprintf(w, `<device-info><vendor-name>Roku</vendor-name><model-name>Roku TV</model-name><is-tv>true</is-tv><power-mode>PowerOn</power-mode><wifi-mac>%s</wifi-mac></device-info>`, mac)
					return
				}
				if changed.Load() {
					replacement.ServeHTTP(w, r)
					return
				}
				if r.Method == http.MethodPost {
					changed.Store(true)
				}
				original.ServeHTTP(w, r)
			}))
			defer server.Close()
			host, port, err := net.SplitHostPort(server.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			h.ConfigTOML(fmt.Sprintf("[tv.living]\nkind='roku'\nhost='%s'\napi_port=%s\n", host, port))
			if mode == "between letters" {
				h.Run("rimokon", "type", "--enter", "abc").WantMatch(1, "", `rimokon: .*Roku identity changed.*\n`)
				if state := h.sim.State(); state.Text != "a" || !slices.Equal(state.Keys, []string{"Lit_a"}) {
					t.Errorf("original received wrong effects: text=%q keys=%v", state.Text, state.Keys)
				}
			} else {
				h.Run("rimokon", "key", "home").WantMatch(1, "", `rimokon: .*Roku.*valid MAC address.*\n`)
				h.wantNoEffects()
			}
			if state := other.State(); len(state.Keys) != 0 || state.Text != "" || len(state.Launches) != 0 {
				t.Fatalf("replacement received remote effects: text=%q keys=%v launches=%v", state.Text, state.Keys, state.Launches)
			}
		})
	}
}
