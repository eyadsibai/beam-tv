//go:build linux || darwin

// Package appbuttons is beam's contract with the remotes' app buttons (the Mac app's and the
// Omarchy remote's): each favourite (apps) that `beam -t <tv> apps --json` gives a
// button opens on that TV with `beam -t <tv> tv app <id>`, as the remotes run them, the
// remote's own connection to the TV open or not (#303).
package appbuttons

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

// favourites are apps Beam knows by name, and a package written out.
var favourites = []string{"Netflix", "YouTube", "Prime Video", "Plex", "Shahid", "Kodi", "com.example.app"}

func TestAppButtons_AndroidTV(t *testing.T) {
	t.Parallel()
	for name, remoteOpen := range map[string]bool{"alone": false, "with the remote open": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, sim := androidTV(t)
			if remoteOpen { // the remote's beam tv pipe, as both remotes keep one while open
				p := h.Start("-t", "living", "tv", "pipe")
				h.Until("the pipe's ready line", func() bool { return strings.Contains(p.Out(), `"ready"`) })
				defer func() {
					p.CloseInput()
					if r := p.Wait(); r.Code != 0 {
						t.Errorf("beam tv pipe: exit %d, stderr %q", r.Code, r.Err)
					}
				}()
			}
			ids := buttons(t, h)
			var want []string
			for _, id := range ids {
				h.Beam("-t", "living", "tv", "app", id).Want(0, "", "")
				want = append(want, "market://launch?id="+id)
			}
			var st atvremote.State
			sim.State(&st)
			if !slices.Equal(st.Launches, want) {
				t.Errorf("the TV was asked to open %q, want %q", st.Launches, want)
			}
		})
	}
}

// androidTV is a home with two TVs: living, a simulated Android TV paired with this machine,
// and den, the current one, where nothing answers. The buttons are living's.
func androidTV(t *testing.T) (*contract.Home, *contract.Sim) {
	t.Helper()
	certPEM, keyPEM, err := remotev2.MakeIdentity("Beam")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode(certPEM)
	cert, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	h := contract.New(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return atvremote.Start(atvremote.Options{Host: contract.Loopback(t), Paired: []*x509.Certificate{cert}})
	})
	s := sim.Simulator.(*atvremote.Sim)
	apps, err := json.Marshal(favourites)
	if err != nil {
		t.Fatal(err)
	}
	h.ConfigTOML("default = 'den'\napps = " + string(apps) + "\n" +
		"[tv.living]\nkind = 'androidtv'\nhost = '" + sim.Host() + "'\napi_port = " + strconv.Itoa(s.APIPort()) +
		"\npair_port = " + strconv.Itoa(s.PairPort()) + "\nmac = '" + atvremote.DefaultMAC + "'\n" +
		"[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.9'\n")
	if err := os.MkdirAll(h.Path("config/beam/keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("config/beam/keys/androidtv-cert.pem", string(certPEM), 0o600)
	h.File("config/beam/keys/androidtv-key.pem", string(keyPEM), 0o600)
	return h, sim
}

// buttons are the ids beam -t living apps --json gives a button: the available ones, as the
// remotes take them. Every favourite has one on an Android TV.
func buttons(t *testing.T, h *contract.Home) []string {
	t.Helper()
	r := h.Beam("-t", "living", "apps", "--json")
	var said struct {
		TV   string
		Apps []struct {
			Name, ID  string
			Available bool
		}
	}
	if err := json.Unmarshal([]byte(r.Out), &said); r.Code != 0 || err != nil {
		t.Fatalf("beam -t living apps --json: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	var ids []string
	for _, a := range said.Apps {
		if !a.Available || a.ID == "" {
			t.Errorf("no button for %s on living: %+v", a.Name, a)
			continue
		}
		ids = append(ids, a.ID)
	}
	if said.TV != "living" || len(ids) != len(favourites) {
		t.Fatalf("beam -t living apps --json listed %q for %q", ids, said.TV)
	}
	return ids
}
