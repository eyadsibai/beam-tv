//go:build linux || darwin

// Package infokey is beam's contract for the Info key on an Android TV, which is OK held down
// (#305): however beam is ended while it holds OK, the TV is told to let go first, so it's
// never left with OK held. The remotes end beam tv pipe with SIGTERM (the Mac app) or by
// stopping it (Omarchy's, as on a power change), and a terminal with Ctrl-C or by closing.
package infokey

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

func TestInfoKey_OKIsLetGoOfWhenBeamIsEnded(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		for _, pipe := range []bool{false, true} {
			name := map[bool]string{false: "beam tv key info", true: "beam tv pipe"}[pipe] + ", " + sig.String()
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				h, sim := androidTV(t)
				var p *contract.Process
				if pipe {
					p = h.Start("tv", "pipe")
					h.Until("the pipe's ready line", func() bool { return strings.Contains(p.Out(), `"ready"`) })
					p.Write("key info\n")
				} else {
					p = h.Start("tv", "key", "info")
				}
				h.Until("OK held down", func() bool { return len(held(sim)) > 0 })
				p.Signal(sig)
				r := p.Wait()
				if ks := held(sim); len(ks) != 2 || ks[1].Direction != int(remotev2.EndLong) {
					t.Errorf("the TV got %+v, want OK held and let go of (StartLong, EndLong)", ks)
				}
				if r.Code != -int(sig) {
					t.Errorf("exit %d, want ended by %v; stderr %q", r.Code, sig, r.Err)
				}
			})
		}
	}
}

// held is what the TV got of OK's long press: StartLong, then EndLong.
func held(sim *contract.Sim) []atvremote.Key {
	var st atvremote.State
	sim.State(&st)
	var ks []atvremote.Key
	for _, k := range st.Keys {
		if k.Code == int(remotev2.KeyDpadCenter) && k.Direction != int(remotev2.Short) {
			ks = append(ks, k)
		}
	}
	return ks
}

// androidTV is a home whose TV, living, is a simulated Android TV paired with this machine.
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
	h.Config(`BEAM_TV_living="androidtv ` + sim.Host() + ` api_port=` + strconv.Itoa(s.APIPort()) + ` pair_port=` +
		strconv.Itoa(s.PairPort()) + ` mac=` + atvremote.DefaultMAC + `"`)
	if err := os.MkdirAll(h.Path("config/beam/keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("config/beam/keys/androidtv-cert.pem", string(certPEM), 0o600)
	h.File("config/beam/keys/androidtv-key.pem", string(keyPEM), 0o600)
	return h, sim
}
