//go:build linux || darwin

// Package chromecast holds beam's Google Cast commands to the same output, exit
// status and device effects in both dispatchers. The unchanged Cast simulator
// serves its receiver and Eureka endpoints on a loopback address of the test's
// own. YouTube gets as far as the simulator's screen ID; outbound HTTPS goes to
// the dead proxy provided by contract.New.
package chromecast

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const (
	deviceName = "Kitchen TV"
	nowhere    = "127.0.0.9"
	video      = "dQw4w9WgXcQ"
	mdx        = "urn:x-cast:com.google.youtube.mdx"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

type castSim struct {
	host string
	proc *contract.Process
}

func (s *castSim) Host() string     { return s.host }
func (s *castSim) ControlPort() int { return 8008 }

func (s *castSim) Close() error {
	if !s.proc.Ended() {
		s.proc.Signal(syscall.SIGTERM)
	}
	s.proc.Wait()
	return nil
}

type home struct {
	*contract.Home
	t   *testing.T
	sim *contract.Sim
}

func newCast(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t), t: t}
	for _, tool := range []string{"python3", "openssl"} {
		path, err := exec.LookPath(tool)
		contract.Need(t, err == nil, "the Cast simulator needs "+tool)
		if tool == "openssl" {
			// Keep the general contract home allowlist unchanged. Only the
			// simulator uses this stand-in, to make its throwaway certificate.
			h.Stub(tool, "exec "+py.ShellQuote(path)+` "$@"`)
		}
	}
	host := contract.Loopback(t, 8009, 8443, 8008)
	h.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		script := py.ShellQuote(contract.Repo("tests", "sim", "cast_sim.py"))
		p := h.Script("exec python3 -B " + script + " --host " + host)
		p.CloseInput()
		h.Within(60*time.Second, "the Cast simulator to start", func() bool {
			return strings.Contains(p.Out(), "Cast simulator on "+host) || p.Ended()
		})
		if p.Ended() {
			return nil, fmt.Errorf("Cast simulator exited: %q", p.Wait().Err)
		}
		return &castSim{host, p}, nil
	})
	h.Stub("avahi-resolve", "exit 1")
	h.Stub("uv", `printf '%s\n' "$*" >>"$HOME/uv-runs"; exit 127`)
	t.Cleanup(func() {
		if out, err := os.ReadFile(h.Path("uv-runs")); err == nil {
			t.Errorf("a Cast command ran uv: %q", out)
		} else if !os.IsNotExist(err) {
			t.Error(err)
		}
	})
	h.tv(h.sim.Host())
	return h
}

func (h *home) tv(host string) {
	h.t.Helper()
	h.Config("BEAM_TV=kitchen", `BEAM_TV_kitchen="chromecast `+host+`"`)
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
	return "beam: kitchen is a Google Cast device (kind chromecast): beam cast, vol, mute, and beam tv play, pause, stop, youtube work; '" +
		word + "' doesn't\n"
}
