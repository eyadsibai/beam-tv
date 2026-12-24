//go:build linux || darwin

// Package chromecast holds beam's Google Cast commands to the same output, exit
// status and device effects. The native Cast simulator
// serves its receiver and Eureka endpoints on a loopback address of the test's
// own. YouTube gets as far as the simulator's screen ID; outbound HTTPS goes to
// the dead proxy provided by contract.New.
package chromecast

import (
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/cast"
)

const (
	deviceName = "Kitchen TV"
	nowhere    = "127.0.0.9"
	video      = "dQw4w9WgXcQ"
	mdx        = "urn:x-cast:com.google.youtube.mdx"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

type home struct {
	*contract.Home
	t   *testing.T
	sim *timedCastControl
}

// Log phases separately from the elapsed test duration, which includes the
// wait for other tests on the Mac's only loopback address. Labels contain no
// addresses, credentials, command arguments or request bodies.
func castPhase(t *testing.T, phase string, began time.Time) {
	t.Helper()
	t.Logf("cast-phase %s %s", phase, time.Since(began))
}

type timedCastClose struct {
	contract.Simulator
	t *testing.T
}

func (s timedCastClose) Close() error {
	defer castPhase(s.t, "simulator-close", time.Now())
	return s.Simulator.Close()
}

type timedCastControl struct {
	*contract.Sim
	t *testing.T
}

func (s *timedCastControl) Set(values map[string]any) {
	s.t.Helper()
	defer castPhase(s.t, "control-set", time.Now())
	s.Sim.Set(values)
}

func (s *timedCastControl) State(state any) {
	s.t.Helper()
	defer castPhase(s.t, "control-state", time.Now())
	s.Sim.State(state)
}

func (h *home) Beam(args ...string) *contract.Result {
	h.t.Helper()
	defer castPhase(h.t, "beam", time.Now())
	return h.Home.Beam(args...)
}

func newCast(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	var cleanupStart time.Time
	t.Cleanup(func() {
		if !cleanupStart.IsZero() {
			castPhase(t, "cleanup", cleanupStart)
		}
	})
	began := time.Now()
	h := &home{Home: contract.New(t), t: t}
	castPhase(t, "home", began)
	began = time.Now()
	host := contract.Loopback(t, cast.CastPort, cast.HTTPSPort, cast.HTTPPort)
	castPhase(t, "lease", began)
	began = time.Now()
	device := contract.NewSim(t, func() (contract.Simulator, error) {
		simulator, err := cast.Start(cast.Options{Host: host})
		if err != nil {
			return nil, err
		}
		return timedCastClose{Simulator: simulator, t: t}, nil
	})
	castPhase(t, "simulator-start", began)
	h.sim = &timedCastControl{Sim: device, t: t}
	began = time.Now()
	h.Stub("avahi-resolve", "exit 1")
	for _, tool := range []string{"uv", "openssl"} {
		h.Stub(tool, `printf '%s\n' "$*" >>"$HOME/`+tool+`-runs"; exit 127`)
	}
	t.Cleanup(func() {
		for _, tool := range []string{"uv", "openssl"} {
			if out, err := os.ReadFile(h.Path(tool + "-runs")); err == nil {
				t.Errorf("a Cast command ran %s: %q", tool, out)
			} else if !os.IsNotExist(err) {
				t.Error(err)
			}
		}
	})
	h.tv(h.sim.Host())
	castPhase(t, "configuration", began)
	operationsStart := time.Now()
	t.Cleanup(func() {
		cleanupStart = time.Now()
		castPhase(t, "operations", operationsStart)
	})
	return h
}

// The certificate is generated in Go. Running the full simulator no longer
// requires the openssl executable in the sealed home's PATH.
func TestSimulatorDoesNotNeedOpenssl(t *testing.T) {
	h := newCast(t)
	// Prove that the tripwire notices any openssl invocation. The device's
	// native certificate generation and every Beam command leave it untouched.
	h.Script("openssl version").Wait().Want(127, "", "")
	path := h.Path("openssl-runs")
	if data, err := os.ReadFile(path); err != nil || string(data) != "version\n" {
		t.Fatalf("openssl tripwire noted %q, %v", data, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	h.Beam("status").Want(0, textStatus(deviceName, "idle", "30"), "")
}

func (h *home) tv(host string) {
	h.t.Helper()
	h.ConfigTOML("default = 'kitchen'\n[tv.kitchen]\nkind = 'chromecast'\nhost = '" + (host) + "'\n")
}

func (h *home) reset() {
	h.t.Helper()
	h.sim.Set(map[string]any{"reset": true, "refuse": false})
}

type message struct {
	NS   string
	Type string
	Dest string
}

type eurekaRequest struct {
	Port int
	Host string
}

type castState struct {
	App         string
	Volume      int
	Muted       bool
	Connections int
	Eureka      []eurekaRequest
	ScreenIDs   []string `json:"screen_ids"`
	Media       *struct{ State string }
	Messages    []message
}

func (h *home) state() castState {
	h.t.Helper()
	var state castState
	h.sim.State(&state)
	return state
}

func (h *home) sent() []message {
	h.t.Helper()
	return slices.DeleteFunc(h.state().Messages, func(m message) bool { return m.NS == "tp.heartbeat" })
}

func (h *home) types(namespace string) (types []string) {
	h.t.Helper()
	for _, m := range h.sent() {
		if m.NS == namespace {
			types = append(types, m.Type)
		}
	}
	return types
}

func (h *home) wantNoMessages() {
	h.t.Helper()
	if messages := h.sent(); len(messages) != 0 {
		h.t.Errorf("the device received %v", messages)
	}
}

func (h *home) wantVolume(volume int, muted bool) {
	h.t.Helper()
	s := h.state()
	if s.Volume != volume || s.Muted != muted {
		h.t.Errorf("device volume %d, muted %t; want %d, %t", s.Volume, s.Muted, volume, muted)
	}
}

func textStatus(name, app, volume string) string {
	return fmt.Sprintf("tv:      %s\npower:   Active\napp:     %s\nvolume:  %s\n", name, app, volume)
}

func unreachable(host string) string {
	return fmt.Sprintf("chromecast: can't reach the Cast device at %s\n", host)
}

func cant(word string) string {
	return "beam: kitchen is a Google Cast device (kind chromecast): rimokon cast, vol, mute, and rimokon tv play, pause, stop, youtube work; '" +
		word + "' doesn't\n"
}
