//go:build linux

// Package latekeys is for what becomes of key presses while a TV doesn't answer (#760): the whole
// program is run with a simulated TV behind a gate (simkit.Gate) that holds what the TV says, or all
// there is, until the test opens it. A press is late by what the program says, or by which side of
// the gate's opening it came on, so a slow computer changes nothing.
package latekeys

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	"github.com/eyadsibai/rimokon/core/internal/sim/cecclient"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

func TestMain(m *testing.M) {
	contract.Main(m, contract.Programs{"cec-client": heldClient})
}

// heldClient is cec-client, which waits before it opens the adapter while the TV is held.
func heldClient(args []string) int {
	for {
		if _, err := os.Stat(os.Getenv("HOME") + "/held"); err != nil {
			return cecclient.Main(args)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// got is what reached the TV: the keys in order (volume steps too, however they came), and the text.
type got struct {
	keys []string
	text string
}

// tv is a home with one simulated TV, and the gate before it.
type tv struct {
	*contract.Home
	t       *testing.T
	kind    string
	hold    func(simkit.Hold)
	release func()
	drop    func()
	stall   func() // LG: its next connection is ignored
	got     func() got
	did     func() []string             // all that keys, clicks and the pointer did there
	edges   func() (n int, last string) // Samsung: a held key's press and release
}

const limits = `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=60},{from="12:00",to="00:00",max=60}]
`

// changed is what of these changed.
func changed(volume, muted, power bool) (what []string) {
	for name, is := range map[string]bool{"volume": volume, "muted": muted, "power": power} {
		if is {
			what = append(what, name)
		}
	}
	return what
}

// steps is n volume steps up from what the volume was.
func steps(now, was int) []string { return slices.Repeat([]string{"VOLUMEUP"}, max(0, now-was)) }

func newTV(t *testing.T, kind string, limited, field bool) *tv {
	t.Helper()
	h := contract.New(t).Without("BEAM_TEST_KEY_WAIT")
	d := &tv{Home: h, t: t, kind: kind}
	more := ""
	if limited {
		more = limits
	}
	if kind == "cec" {
		d.cec(more)
		return d
	}
	g := simkit.NewGate()
	d.hold, d.release, d.drop = g.Hold, g.Release, func() { g.Drop() }
	switch kind {
	case "lg":
		var sim *lg.Sim
		contract.NewSim(t, func() (contract.Simulator, error) {
			var err error
			sim, err = lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), Gate: g})
			return sim, err
		})
		h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '" + sim.Host() + "'\n" + more)
		if r := h.Beam("tv", "status"); r.Code != 0 {
			t.Fatalf("pairing: %q", r.Err)
		}
		must(t, sim.Set(map[string]any{"keyboard": field, "clear": true}))
		d.stall = func() { must(t, sim.Set(map[string]any{"stall_handshakes": 1})) }
		was := sim.State().Volume
		d.got = func() got {
			s := sim.State()
			keys := slices.DeleteFunc(s.Keys, func(k string) bool { return strings.HasPrefix(k, "VOLUME") })
			return got{append(keys, steps(s.Volume, was)...), s.Text}
		}
		d.did = func() []string {
			s := sim.State()
			did := slices.Concat(s.Keys, s.Media, changed(s.Volume != was, s.Muted, s.Power != "Active"))
			for _, p := range s.Pointer {
				if p.Type != "move" || p.DX != "0" || p.DY != "0" { // (one of nothing shows the pointer)
					did = append(did, p.Type)
				}
			}
			return did
		}
	case "samsung":
		var sim *samsung.Sim
		contract.NewSim(t, func() (contract.Simulator, error) {
			var err error
			sim, err = samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...), Gate: g})
			return sim, err
		})
		h.Stub("avahi-resolve", "exit 1")
		h.ConfigTOML("default = 'living'\n[tv.living]\nmac = '" + samsung.DefaultMAC + "'\nkind = 'samsung'\nhost = '" + sim.Host() + "'\n" + more)
		must(t, sim.Set(map[string]any{"next_token": "10203040"}))
		if r := h.Beam("tv", "pair"); r.Code != 0 {
			t.Fatalf("pairing: %q", r.Err)
		}
		must(t, sim.Set(map[string]any{"clear": true, "next_token": "", "record_key_actions": true}))
		d.edges = func() (n int, last string) {
			a := sim.State().KeyActions
			if len(a) > 0 {
				last = a[len(a)-1].Command
			}
			return len(a), last
		}
		names := map[string]string{"KEY_RETURN": "BACK", "KEY_VOLUP": "VOLUMEUP"}
		was := sim.State().Volume
		d.got = func() (g got) {
			s := sim.State()
			for _, a := range s.Keys {
				k, ok := names[a]
				if !ok {
					k = strings.TrimPrefix(a, "KEY_")
				}
				g.keys = append(g.keys, k)
			}
			// With limits on, a step can be a level set over DLNA, not a key
			keys := slices.DeleteFunc(g.keys, func(k string) bool { return k == "VOLUMEUP" })
			return got{keys: append(keys, steps(s.Volume, was)...)}
		}
		d.did = func() []string {
			s := sim.State()
			return append(s.Keys, changed(s.Volume != was, s.Muted, s.Power != "on")...)
		}
	case "androidtv":
		cert, key := identity(t)
		b, _ := pem.Decode(cert)
		known, err := x509.ParseCertificate(b.Bytes)
		must(t, err)
		var sim *atvremote.Sim
		c := contract.NewSim(t, func() (contract.Simulator, error) {
			var err error
			sim, err = atvremote.Start(atvremote.Options{Host: contract.Loopback(t), Paired: []*x509.Certificate{known}, Gate: g})
			return sim, err
		})
		c.Set(map[string]any{"features": 0x1 | 0x2 | 0x4 | 0x20 | 0x40 | 0x200, "ime_field": field})
		must(t, os.MkdirAll(h.Path("config/beam/keys"), 0o700))
		h.File("config/beam/keys/androidtv-cert.pem", string(cert), 0o600)
		h.File("config/beam/keys/androidtv-key.pem", string(key), 0o600)
		h.ConfigTOML(fmt.Sprintf("default = 'living'\n[tv.living]\nkind = 'androidtv'\nhost = '%s'\napi_port = %d\npair_port = %d\nmac = '%s'\n%s",
			sim.Host(), sim.APIPort(), sim.PairPort(), sim.MAC(), more))
		names := map[int]string{3: "HOME", 4: "BACK", 19: "UP", 20: "DOWN", 21: "LEFT", 22: "RIGHT", 23: "ENTER", 24: "VOLUMEUP", 66: "ENTER"}
		d.got = func() (g got) {
			s := sim.State()
			for _, k := range s.Keys {
				n, ok := names[k.Code]
				if !ok {
					n = fmt.Sprint(k.Code)
				}
				g.keys = append(g.keys, n)
			}
			for _, e := range s.Edits {
				g.text += e.Text
			}
			return g
		}
		d.did = func() []string { return d.got().keys } // its volume and mute are keys too
	}
	t.Cleanup(g.Release) // before the simulator ends, which waits for what it says
	return d
}

var identity = func() func(t *testing.T) (cert, key []byte) {
	var once sync.Once
	var cert, key []byte
	var err error
	return func(t *testing.T) ([]byte, []byte) {
		once.Do(func() { cert, key, err = remotev2.MakeIdentity("Beam") })
		must(t, err)
		return cert, key
	}
}()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// cec is a TV over HDMI-CEC with an audio system. Its gate is before the adapter: cec-client is
// stopped as it is, and one started meanwhile waits before it opens the adapter.
func (d *tv) cec(more string) {
	h := d.Home
	h.Install("cec-client")
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'cec'\nhost = 'auto'\n" + more)
	log := h.Path("cec.log")
	d.Home = h.With("CEC_STUB_LOG="+log, "CEC_STUB_AUDIO=14")
	entries := func() []cecclient.Entry {
		e, err := cecclient.ReadLog(log)
		must(d.t, err)
		return e
	}
	var stopped []int
	running := func() (pids []int) {
		for _, e := range entries() {
			if e.PID != 0 {
				line, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", e.PID))
				if strings.Contains(string(line), "cec-client") {
					pids = append(pids, e.PID)
				}
			}
		}
		return pids
	}
	d.hold = func(simkit.Hold) {
		h.File("held", "", 0o600)
		stopped = running()
		for _, p := range stopped {
			must(d.t, syscall.Kill(p, syscall.SIGSTOP))
		}
	}
	d.release = func() {
		os.Remove(h.Path("held"))
		for _, p := range stopped {
			if slices.Contains(running(), p) {
				syscall.Kill(p, syscall.SIGCONT)
			}
		}
		stopped = nil
	}
	d.t.Cleanup(d.release)
	d.drop = func() {}
	names := map[string]string{"tx 40:44:00": "ENTER", "tx 40:44:01": "UP", "tx 40:44:02": "DOWN", "tx 40:44:03": "LEFT",
		"tx 40:44:04": "RIGHT", "tx 40:44:09": "HOME", "tx 40:44:0D": "BACK", "tx 40:44:0d": "BACK", "volup": "VOLUMEUP"}
	d.got = func() (g got) {
		for _, e := range entries() {
			if e.In != nil && names[*e.In] != "" {
				g.keys = append(g.keys, names[*e.In])
			}
		}
		return g
	}
	d.did = func() (did []string) {
		for _, e := range entries() {
			if e.In == nil {
				continue
			}
			switch verb, _, _ := strings.Cut(*e.In, " "); {
			case names[*e.In] != "":
				did = append(did, names[*e.In])
			case verb != "self" && verb != "pow" && verb != "gas" && *e.In != "tx 40:45":
				did = append(did, *e.In)
			}
		}
		return did
	}
}
