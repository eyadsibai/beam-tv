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
	"sync"
	"syscall"
	"testing"
	"time"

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
				h, sim := androidTV(t, nil)
				var p *contract.Process
				if pipe {
					p = h.Start("tv", "pipe")
					h.Until("the pipe's ready line", func() bool { return strings.Contains(p.Out(), `"ready"`) })
					p.Write("key info\n")
				} else {
					p = h.Start("tv", "key", "info")
				}
				h.Until("OK held down", func() bool { return len(held(state(sim))) > 0 })
				p.Signal(sig)
				r := p.Wait()
				if r.Code != -int(sig) {
					t.Errorf("exit %d, want ended by %v; stderr %q", r.Code, sig, r.Err)
				}
				wantReleased(t, h, func() atvremote.State { return state(sim) })
			})
		}
	}
}

func TestInfoKey_ReleaseCanBeBufferedWhenBeamEnds(t *testing.T) {
	resumeRead := make(chan struct{})
	var once sync.Once
	resume := func() { once.Do(func() { close(resumeRead) }) }
	h, sim := androidTV(t, func(code, direction int) {
		if code == int(remotev2.KeyDpadCenter) && direction == int(remotev2.StartLong) {
			<-resumeRead // the next TLS frame can arrive before its reader gets to run
		}
	})
	t.Cleanup(resume)
	p := h.Start("tv", "pipe")
	h.Until("the pipe's ready line", func() bool { return strings.Contains(p.Out(), `"ready"`) })
	sent := time.Now()
	p.Write("key info\n")
	h.Until("OK held down", func() bool { return len(held(state(sim))) > 0 })
	p.Signal(syscall.SIGHUP)
	if r := p.Wait(); r.Code != -int(syscall.SIGHUP) {
		t.Fatalf("exit %d, want ended by SIGHUP; stderr %q", r.Code, r.Err)
	}
	if elapsed := time.Since(sent); elapsed < 700*time.Millisecond {
		t.Errorf("Rimokon ended after %v, before the full Info hold", elapsed)
	}
	first := true
	ks := wantReleased(t, h, func() atvremote.State {
		st := state(sim)
		if first {
			first = false
			if ks := held(st); len(ks) != 1 || ks[0].Direction != int(remotev2.StartLong) || st.Admitted != 1 {
				t.Fatalf("before resuming the receiver: keys %+v, admitted %d", ks, st.Admitted)
			}
			resume() // the first snapshot was taken before the reader could see the release
		}
		return st
	})
	t.Logf("the buffered release arrived; OK held %.3f s", ks[1].At-ks[0].At)
}

func wantReleased(t *testing.T, h *contract.Home, read func() atvremote.State) []atvremote.Key {
	t.Helper()
	// The sender has exited, but the last frame may still be buffered. The TV removes
	// the admitted connection only after its receiving loop has finished.
	var drained atvremote.State
	h.Until("the remote to finish reading", func() bool {
		drained = read()
		return drained.Admitted == 0
	})
	ks := held(drained)
	if len(ks) != 2 || ks[0].Direction != int(remotev2.StartLong) || ks[1].Direction != int(remotev2.EndLong) {
		t.Fatalf("the TV got %+v, want OK held and let go of (StartLong, EndLong)", ks)
	}
	return ks
}

func state(sim *contract.Sim) atvremote.State {
	var st atvremote.State
	sim.State(&st)
	return st
}

// held is what the TV got of OK's long press: StartLong, then EndLong.
func held(st atvremote.State) []atvremote.Key {
	var ks []atvremote.Key
	for _, k := range st.Keys {
		if k.Code == int(remotev2.KeyDpadCenter) && k.Direction != int(remotev2.Short) {
			ks = append(ks, k)
		}
	}
	return ks
}

// androidTV is a home whose TV, living, is a simulated Android TV paired with this machine.
func androidTV(t *testing.T, afterKey func(code, direction int)) (*contract.Home, *contract.Sim) {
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
		return atvremote.Start(atvremote.Options{Host: contract.Loopback(t), Paired: []*x509.Certificate{cert}, AfterKey: afterKey})
	})
	s := sim.Simulator.(*atvremote.Sim)
	h.ConfigTOML("[tv.living]\napi_port = " + (strconv.Itoa(s.APIPort())) + "\npair_port = " + (strconv.Itoa(s.PairPort())) + "\nmac = '" + (atvremote.DefaultMAC) + "'\nkind = 'androidtv'\nhost = '" + (sim.Host()) + "'\n")
	if err := os.MkdirAll(h.Path("config/beam/keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("config/beam/keys/androidtv-cert.pem", string(certPEM), 0o600)
	h.File("config/beam/keys/androidtv-key.pem", string(keyPEM), 0o600)
	return h, sim
}
